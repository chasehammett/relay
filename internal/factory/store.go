package factory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store keeps items as JSON files under <repo>/.relay/factory/items/<id>/,
// with each stage's output beside them, and appends every change to
// events.jsonl. One process owns a store at a time (relay serve or relay
// factory run); a lock file enforces that.
type Store struct {
	Dir string // .relay/factory

	mu    sync.Mutex
	items map[string]*Item
	ev    *os.File
	subs  map[chan Event]struct{}
	lock  string
	// activity is each item's recent live log, newest last. It lives in
	// memory only: it shows what a station is doing now, and the stage
	// documents and run files are the durable record.
	activity map[string][]Activity
}

// Activity is one line of an item's live log.
type Activity struct {
	Time   time.Time `json:"time"`
	Stage  string    `json:"stage,omitempty"`
	Source string    `json:"source,omitempty"` // the agent, or "relay" for pipeline steps
	Text   string    `json:"text"`
	Err    bool      `json:"err,omitempty"`
}

const activityKeep = 300

// Log appends a line to an item's live log and tells subscribers.
func (s *Store) Log(id string, a Activity) {
	if a.Time.IsZero() {
		a.Time = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := append(s.activity[id], a)
	if len(l) > activityKeep {
		l = l[len(l)-activityKeep:]
	}
	s.activity[id] = l
	e := Event{Time: a.Time, Item: id, Kind: "activity", Stage: a.Stage, Detail: a.Text}
	for c := range s.subs {
		select {
		case c <- e:
		default:
		}
	}
}

// Recent returns the newest n lines across every item, newest first, each
// tagged with its item.
func (s *Store) Recent(n int) []ItemActivity {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []ItemActivity
	for id, l := range s.activity {
		for _, a := range l {
			all = append(all, ItemActivity{Item: id, Activity: a})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Time.After(all[j].Time) })
	if len(all) > n {
		all = all[:n]
	}
	return all
}

// ItemActivity is a live-log line with the item it belongs to.
type ItemActivity struct {
	Item string `json:"item"`
	Activity
}

// ActivityOf returns a copy of an item's live log.
func (s *Store) ActivityOf(id string) []Activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Activity(nil), s.activity[id]...)
}

// Event is one line of events.jsonl and one message to live subscribers.
type Event struct {
	Time   time.Time `json:"time"`
	Item   string    `json:"item,omitempty"`
	Kind   string    `json:"kind"` // created, stage, status, line
	Stage  string    `json:"stage,omitempty"`
	Status string    `json:"status,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// ErrNotFound is returned for an unknown item id.
var ErrNotFound = errors.New("no such item")

// OpenStore loads every item in dir and takes the lock. Items a crashed
// process left running are put back in the queue.
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "items"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{Dir: dir, items: map[string]*Item{}, subs: map[chan Event]struct{}{},
		lock: filepath.Join(dir, "lock"), activity: map[string][]Activity{}}
	if err := s.takeLock(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "items"))
	if err != nil {
		s.releaseLock()
		return nil, err
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, "items", e.Name(), "item.json"))
		if err != nil {
			continue // a directory being created, or not an item
		}
		var it Item
		if err := json.Unmarshal(b, &it); err != nil {
			s.releaseLock()
			return nil, fmt.Errorf("item %s: %w", e.Name(), err)
		}
		if it.Status == Running {
			it.Status = Queued
			if n := len(it.History); n > 0 && it.History[n-1].Ended.IsZero() {
				it.History[n-1].Ended = time.Now()
				it.History[n-1].Result = "error"
				it.History[n-1].Summary = "interrupted: relay stopped while this stage ran"
			}
		}
		s.items[it.ID] = &it
	}
	s.ev, err = os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		s.releaseLock()
		return nil, err
	}
	return s, nil
}

// takeLock creates the lock file holding our pid. A lock left by a process
// that no longer exists is taken over.
func (s *Store) takeLock() error {
	for range 2 {
		f, err := os.OpenFile(s.lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			return f.Close()
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		b, _ := os.ReadFile(s.lock)
		var pid int
		_, _ = fmt.Sscanf(string(b), "%d", &pid)
		if pid > 0 && processAlive(pid) {
			return fmt.Errorf("the factory in %s is already open (pid %d); stop that relay first", s.Dir, pid)
		}
		_ = os.Remove(s.lock)
	}
	return fmt.Errorf("could not lock %s", s.lock)
}

func (s *Store) releaseLock() { _ = os.Remove(s.lock) }

// Close releases the lock and the event log.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.subs {
		close(c)
		delete(s.subs, c)
	}
	s.releaseLock()
	return s.ev.Close()
}

// ItemDir is where an item's record and stage outputs live.
func (s *Store) ItemDir(id string) string { return filepath.Join(s.Dir, "items", id) }

// Add creates a queued item at the first stage.
func (s *Store) Add(title, description, firstStage string) (*Item, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("an item needs a title")
	}
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	now := time.Now()
	it := &Item{ID: now.Format("0102-1504") + "-" + hex.EncodeToString(b), Title: title,
		Description: strings.TrimSpace(description), Created: now, Updated: now,
		Stage: firstStage, Status: Queued, Visits: map[string]int{}}
	if sl := slug(title); sl != "" {
		it.ID += "-" + sl
	}
	if err := os.MkdirAll(s.ItemDir(it.ID), 0o755); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[it.ID] = it
	if err := s.saveLocked(it); err != nil {
		return nil, err
	}
	s.emitLocked(Event{Item: it.ID, Kind: "created", Stage: firstStage, Status: Queued, Detail: title})
	return clone(it), nil
}

// Get returns a copy of an item.
func (s *Store) Get(id string) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	return clone(it), nil
}

// List returns copies of every item, newest first.
func (s *Store) List() []*Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Item, 0, len(s.items))
	for _, it := range s.items {
		out = append(out, clone(it))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Update applies f to the stored item and saves it. f runs under the lock,
// so read-modify-write sequences cannot interleave.
func (s *Store) Update(id string, f func(*Item) error) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	before := *it
	work := clone(it)
	if err := f(work); err != nil {
		return nil, err
	}
	work.Updated = time.Now()
	s.items[id] = work
	if err := s.saveLocked(work); err != nil {
		s.items[id] = &before
		return nil, err
	}
	if work.Stage != before.Stage || work.Status != before.Status {
		s.emitLocked(Event{Item: id, Kind: "status", Stage: work.Stage, Status: work.Status, Detail: work.Reason})
	}
	return clone(work), nil
}

// WriteArtifact stores a stage's output and returns its file name.
func (s *Store) WriteArtifact(id, name, content string) (string, error) {
	p := filepath.Join(s.ItemDir(id), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return "", err
	}
	return name, nil
}

// ReadArtifact returns a stored output. Names are plain file names only.
func (s *Store) ReadArtifact(id, name string) (string, error) {
	if name == "" || name != filepath.Base(name) || name == "item.json" || strings.HasPrefix(name, ".") {
		return "", errors.New("bad artifact name")
	}
	if _, err := s.Get(id); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(s.ItemDir(id), name))
	return string(b), err
}

// Emit records a line-level event (stop, start).
func (s *Store) Emit(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(e)
}

// Subscribe returns a channel of live events. Slow readers miss events
// rather than stall the line; cancel with Unsubscribe.
func (s *Store) Subscribe() chan Event {
	c := make(chan Event, 64)
	s.mu.Lock()
	s.subs[c] = struct{}{}
	s.mu.Unlock()
	return c
}

// Unsubscribe stops and closes a subscription.
func (s *Store) Unsubscribe(c chan Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[c]; ok {
		delete(s.subs, c)
		close(c)
	}
}

func (s *Store) emitLocked(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if b, err := json.Marshal(e); err == nil {
		_, _ = s.ev.Write(append(b, '\n'))
	}
	for c := range s.subs {
		select {
		case c <- e:
		default:
		}
	}
}

func (s *Store) saveLocked(it *Item) error {
	b, err := json.MarshalIndent(it, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(s.ItemDir(it.ID), "item.json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func clone(it *Item) *Item {
	c := *it
	c.Visits = make(map[string]int, len(it.Visits))
	for k, v := range it.Visits {
		c.Visits[k] = v
	}
	c.History = append([]Step(nil), it.History...)
	c.RunIDs = append([]string(nil), it.RunIDs...)
	return &c
}
