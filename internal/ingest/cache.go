package ingest

import (
	"bufio"
	"container/list"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"magnetharvester/internal/config"
	"magnetharvester/internal/model"
)

type record struct {
	ID       string
	Count    int   `json:"Count,omitempty"`
	Retained int   `json:"Retained,omitempty"`
	Scraped  int64 `json:"Scraped,omitempty"`
	Private  bool  `json:"Private,omitempty"`
}
type entry struct {
	Key   string
	Value record
}
type lru struct {
	max   int
	keys  map[string]*list.Element
	order list.List
}

func newLRU(n int) *lru { return &lru{max: n, keys: map[string]*list.Element{}} }
func (l *lru) get(k string) (record, bool) {
	e, ok := l.keys[k]
	if !ok {
		return record{}, false
	}
	l.order.MoveToFront(e)
	return e.Value.(entry).Value, true
}
func (l *lru) put(k string, v record) {
	if e := l.keys[k]; e != nil {
		l.order.MoveToFront(e)
		e.Value = entry{k, v}
		return
	}
	l.keys[k] = l.order.PushFront(entry{k, v})
	if len(l.keys) > l.max {
		last := l.order.Back()
		delete(l.keys, last.Value.(entry).Key)
		l.order.Remove(last)
	}
}

type index struct {
	mu            sync.Mutex
	known, failed *lru
	active        map[string]struct{}
	staged        map[string]record
	cfg           config.Config
	snapshot      string
}

func newIndex(c config.Config, file string) *index {
	return &index{known: newLRU(c.Cache.Known), failed: newLRU(c.Cache.Failed), active: map[string]struct{}{}, staged: map[string]record{}, cfg: c, snapshot: file}
}
func aliases(t model.Torrent) []string {
	var keys []string
	if t.V1 != "" {
		keys = append(keys, t.Scope+":"+t.V1)
	}
	if t.V2 != "" {
		keys = append(keys, t.Scope+":"+t.V2, t.Scope+":"+t.V2[:40])
	}
	return keys
}
func (i *index) publish(t model.Torrent, ack bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, k := range aliases(t) {
		r := record{ID: t.ID, Retained: len(t.Files), Count: int(t.FileCount), Private: t.Private}
		if prev, ok := i.staged[k]; ok {
			r.Scraped = prev.Scraped
			if prev.Retained > r.Retained {
				continue
			}
		}
		if ack {
			delete(i.staged, k)
			if old, ok := i.known.get(k); ok {
				if old.Retained > r.Retained {
					continue
				}
				r.Scraped = max(old.Scraped, r.Scraped)
			}
			i.known.put(k, r)
		} else {
			i.staged[k] = r
		}
	}
}
func (i *index) claim(k string) (bool, string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if _, ok := i.active[k]; ok {
		return false, ""
	}
	if _, ok := i.staged[k]; ok {
		return false, ""
	}
	if r, ok := i.known.get(k); ok && (r.Private || r.Retained >= min(i.cfg.Crawler.SaveFilesThreshold, r.Count)) {
		if r.Private {
			return false, ""
		}
		return false, r.ID
	}
	if prev, ok := i.failed.get(k); ok && time.Now().Unix() < prev.Scraped {
		return false, ""
	}
	if len(i.active)+len(i.staged) >= i.cfg.Cache.Pending {
		return false, ""
	}
	i.active[k] = struct{}{}
	return true, ""
}
func (i *index) finish(k string, failed bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.active, k)
	if failed {
		i.failed.put(k, record{Scraped: time.Now().Unix() + int64(i.cfg.Cache.FailedTTL)})
	}
}
func (i *index) scrape(k string, request bool) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	r, pending := i.staged[k]
	if !pending {
		var ok bool
		r, ok = i.known.get(k)
		if !ok {
			return ""
		}
	}
	if r.Private {
		return ""
	}
	now := time.Now().Unix()
	if request {
		if pending || now < r.Scraped+int64(i.cfg.Crawler.RescrapeIntervalHours)*3600 {
			return ""
		}
		// Short reservation prevents concurrent requests. Failed estimates retry later.
		r.Scraped = now - int64(i.cfg.Crawler.RescrapeIntervalHours)*3600 + 60
	} else {
		r.Scraped = now
	}
	if pending {
		i.staged[k] = r
	} else {
		i.known.put(k, r)
	}
	return r.ID
}

// A hot-cache snapshot is a performance optimization only. The durable outbox
// holds unacknowledged writes and is recovered independently.
func (i *index) load() error {
	if !i.cfg.Cache.Persistent {
		return nil
	}
	f, err := os.Open(i.snapshot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		var e entry
		if err = json.Unmarshal(s.Bytes(), &e); err != nil {
			return err
		}
		i.known.put(e.Key, e.Value)
	}
	return s.Err()
}
func (i *index) save() error {
	if !i.cfg.Cache.Persistent {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(i.snapshot), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(i.snapshot+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for e := i.known.order.Back(); e != nil; e = e.Prev() {
		if err = enc.Encode(e.Value); err != nil {
			f.Close()
			return err
		}
	}
	if err = errors.Join(w.Flush(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), i.snapshot)
}
