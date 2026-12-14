package ledger

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
)

type spyWriter struct {
	mu      sync.Mutex
	batches [][]model.UsageLedger
	onWrite func(ctx context.Context, entries []model.UsageLedger) error
	wroteCh chan int
}

func newSpyWriter() *spyWriter {
	return &spyWriter{wroteCh: make(chan int, 64)}
}

func (s *spyWriter) BatchInsertLedger(ctx context.Context, entries []model.UsageLedger) error {
	cp := append([]model.UsageLedger(nil), entries...)
	s.mu.Lock()
	s.batches = append(s.batches, cp)
	s.mu.Unlock()

	if s.onWrite != nil {
		if err := s.onWrite(ctx, cp); err != nil {
			return err
		}
	}
	select {
	case s.wroteCh <- len(cp):
	default:
	}
	return nil
}

func (s *spyWriter) totalEntries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, b := range s.batches {
		total += len(b)
	}
	return total
}

func (s *spyWriter) batchSizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	sizes := make([]int, len(s.batches))
	for i, b := range s.batches {
		sizes[i] = len(b)
	}
	return sizes
}

func makeEntry(i int) model.UsageLedger {
	return model.UsageLedger{
		RequestId:        fmt.Sprintf("req-%d", i),
		ApiKeyId:         1,
		Model:            "mock-gpt-4o",
		PromptTokens:     10,
		CompletionTokens: 20,
		CostMicro:        120,
	}
}

func TestWorker_FlushByBatchSize(t *testing.T) {
	writer := newSpyWriter()
	w := NewWorker(writer, Config{
		BufferSize:    16,
		BatchSize:     3,
		FlushInterval: 10 * time.Second,
	})
	defer func() { _ = w.Close(t.Context()) }()

	for i := range 3 {
		if !w.Enqueue(makeEntry(i)) {
			t.Fatalf("enqueue %d failed", i)
		}
	}

	select {
	case n := <-writer.wroteCh:
		if n != 3 {
			t.Fatalf("flushed batch size = %d, want 3", n)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for batch-size flush")
	}
}

func TestWorker_FlushByInterval(t *testing.T) {
	writer := newSpyWriter()
	w := NewWorker(writer, Config{
		BufferSize:    16,
		BatchSize:     10,
		FlushInterval: 30 * time.Millisecond,
	})
	defer func() { _ = w.Close(t.Context()) }()

	if !w.Enqueue(makeEntry(1)) {
		t.Fatal("enqueue failed")
	}

	select {
	case n := <-writer.wroteCh:
		if n != 1 {
			t.Fatalf("flushed batch size = %d, want 1", n)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for interval flush")
	}
}

func TestWorker_DropWhenQueueFull(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	writer := newSpyWriter()
	writer.onWrite = func(ctx context.Context, entries []model.UsageLedger) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-block
		return nil
	}

	w := NewWorker(writer, Config{
		BufferSize:    2,
		BatchSize:     1,
		FlushInterval: time.Second,
	})
	defer func() {
		close(block)
		_ = w.Close(t.Context())
	}()

	if !w.Enqueue(makeEntry(0)) {
		t.Fatal("first enqueue should succeed")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("writer did not start")
	}

	if !w.Enqueue(makeEntry(1)) || !w.Enqueue(makeEntry(2)) {
		t.Fatal("expected buffer to accept 2 entries")
	}
	if w.Enqueue(makeEntry(3)) {
		t.Fatal("expected Enqueue to return false when queue is full")
	}
}

func TestWorker_CloseDrainsRemainingAndRejectsNew(t *testing.T) {
	writer := newSpyWriter()
	w := NewWorker(writer, Config{
		BufferSize:    16,
		BatchSize:     10,
		FlushInterval: 10 * time.Second,
	})

	for i := range 4 {
		if !w.Enqueue(makeEntry(i)) {
			t.Fatalf("enqueue %d failed", i)
		}
	}

	closeCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	if got := writer.totalEntries(); got != 4 {
		t.Fatalf("total flushed = %d, want 4 (batches=%v)", got, writer.batchSizes())
	}
	if w.Enqueue(makeEntry(99)) {
		t.Fatal("Enqueue after Close must return false")
	}
}

func TestWorker_ConcurrentEnqueueAndClose(t *testing.T) {
	writer := newSpyWriter()
	w := NewWorker(writer, Config{
		BufferSize:    64,
		BatchSize:     8,
		FlushInterval: 20 * time.Millisecond,
	})

	var accepted atomic.Int64
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				if w.Enqueue(makeEntry(id*100 + i)) {
					accepted.Add(1)
				}
			}
		}(g)
	}

	time.Sleep(2 * time.Millisecond)
	closeCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	wg.Wait()

	if got := int64(writer.totalEntries()); got != accepted.Load() {
		t.Fatalf("flushed=%d, accepted=%d (lost entries on shutdown)", got, accepted.Load())
	}
}
