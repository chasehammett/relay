package cache

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestConcurrentUse(t *testing.T) {
	c := New(time.Now)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				k := fmt.Sprint(j % 10)
				c.Set(k, fmt.Sprint(i), time.Minute)
				c.Get(k)
			}
		}(i)
	}
	wg.Wait()
}

func TestExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New(func() time.Time { return now })
	c.Set("a", "1", time.Second)
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("fresh entry: %q %v", v, ok)
	}
	now = now.Add(2 * time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("expired entry returned")
	}
}

func TestLenCountsLiveEntries(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New(func() time.Time { return now })
	c.Set("a", "1", time.Second)
	c.Set("b", "2", time.Minute)
	if c.Len() != 2 {
		t.Fatalf("Len = %d, want 2", c.Len())
	}
}
