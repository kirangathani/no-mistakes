package pipeline

import "sync"

// RunShared carries in-memory run-scoped results one step hands to a later
// step in the same run. It lives on the executor for the run's lifetime and
// is never persisted: on any process boundary the consuming step simply
// falls back to doing its own work.
type RunShared struct {
	mu       sync.Mutex
	prepared bool
}

// EnsurePrepared runs prepare once successfully for this executor lifetime.
// A failed attempt is not cached, so a caller may retry after the underlying
// problem is corrected.
func (s *RunShared) EnsurePrepared(prepare func() error) error {
	if s == nil {
		return prepare()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prepared {
		return nil
	}
	if err := prepare(); err != nil {
		return err
	}
	s.prepared = true
	return nil
}
