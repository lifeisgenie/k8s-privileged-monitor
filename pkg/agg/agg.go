package agg

import (
    "sync"
    "time"

    "k8s-privileged-monitor/pkg/types"
)

type Ring struct {
    cap  int
    data []types.Metrics
    head int
    sz   int
}
func NewRing(capacity int) *Ring { return &Ring{cap: capacity, data: make([]types.Metrics, capacity)} }
func (r *Ring) Add(m types.Metrics) {
    r.data[r.head] = m
    r.head = (r.head + 1) % r.cap
    if r.sz < r.cap { r.sz++ }
}
func (r *Ring) Window(since time.Time) []types.Metrics {
    if r.sz == 0 { return nil }
    out := make([]types.Metrics, 0, r.sz)
    for i:=0; i<r.sz; i++ {
        idx := (r.head - 1 - i + r.cap) % r.cap
        m := r.data[idx]
        if m.Timestamp.Before(since) { break }
        out = append(out, m)
    }
    return out
}

type Store struct {
    mu   sync.RWMutex
    byKey map[string]*Ring
    cap  int
}

func NewStore(capacity int) *Store {
    return &Store{byKey: map[string]*Ring{}, cap: capacity}
}

func keyOf(k types.Key) string {
    return string(k.Kind)+"|"+k.Node+"|"+k.Namespace+"|"+k.Deployment+"|"+k.Pod
}

func (s *Store) Add(k types.Key, m types.Metrics) {
    s.mu.Lock()
    kk := keyOf(k)
    r, ok := s.byKey[kk]
    if !ok {
        r = NewRing(s.cap)
        s.byKey[kk] = r
    }
    s.mu.Unlock()
    r.Add(m)
}

func (s *Store) Window(k types.Key, since time.Time) []types.Metrics {
    s.mu.RLock()
    r := s.byKey[keyOf(k)]
    s.mu.RUnlock()
    if r == nil { return nil }
    return r.Window(since)
}
