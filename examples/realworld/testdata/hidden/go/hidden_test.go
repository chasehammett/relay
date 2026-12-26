package cache

import (
	"sync"
	"testing"
	"time"
)

func TestEntryExpiresAtItsDeadline(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New(func() time.Time { return now })
	c.Set("a", "1", time.Second)
	now = now.Add(time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("an entry is expired once now reaches its deadline")
	}
}

func TestLenSkipsExpired(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New(func() time.Time { return now })
	c.Set("a", "1", time.Second)
	c.Set("b", "2", time.Minute)
	now = now.Add(5 * time.Second)
	if c.Len() != 1 {
		t.Fatalf("Len = %d, want 1", c.Len())
	}
}

func TestLenIsSafeConcurrently(t *testing.T) {
	c := New(time.Now)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Set("k", "v", time.Minute)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = c.Len()
			}
		}()
	}
	wg.Wait()
}
