package ledger

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
)

type BatchWriter interface {
	BatchInsertLedger(ctx context.Context, entries []model.UsageLedger) error
}

type Config struct {
	BufferSize    int
	BatchSize     int
	FlushInterval time.Duration
	WriteTimeout  time.Duration
}

func (c Config) withDefaults() Config {
	if c.BufferSize <= 0 {
		c.BufferSize = 1024
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 50
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = 500 * time.Millisecond
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 3 * time.Second
	}
	return c
}

type Worker struct {
	writer BatchWriter
	config Config
	ch     chan model.UsageLedger
	done   chan struct{}
	mu     sync.RWMutex
	closed bool
}

func NewWorker(writer BatchWriter, cfg Config) *Worker {
	cfg = cfg.withDefaults()
	w := &Worker{
		config: cfg,
		writer: writer,
		ch:     make(chan model.UsageLedger, cfg.BufferSize),
		done:   make(chan struct{}),
	}
	go w.run()
	return w
}
func (w *Worker) Enqueue(entry model.UsageLedger) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return false
	}
	select {
	case w.ch <- entry:
		return true
	default:
		slog.Warn("ledger_queue_full", "request_id", entry.RequestId, "api_key_id", entry.ApiKeyId)
		return false
	}
}
func (w *Worker) flush(entries []model.UsageLedger) {
	if len(entries) == 0 {
		return
	}
	timeoutContext, cancel := context.WithTimeout(context.Background(), w.config.WriteTimeout)
	defer cancel()
	err := w.writer.BatchInsertLedger(timeoutContext, entries)
	if err != nil {
		slog.Error("failed_to_flush_ledger_entries", "count", len(entries), "error", err)
	}
}
func (w *Worker) run() {
	defer close(w.done)
	ticker := time.NewTicker(w.config.FlushInterval)
	defer ticker.Stop()
	batch := make([]model.UsageLedger, 0, w.config.BatchSize)
	for {
		select {
		case entry, ok := <-w.ch:
			{
				if !ok {
					w.flush(batch)
					return
				}
				batch = append(batch, entry)
				if len(batch) >= w.config.BatchSize {
					w.flush(batch)
					batch = batch[:0]
				}
			}
		case <-ticker.C:
			{
				if len(batch) > 0 {
					w.flush(batch)
					batch = batch[:0]
				}
			}
		}
	}
}
func (w *Worker) Close(ctx context.Context) error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.ch)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		{
			return nil
		}
	case <-ctx.Done():
		{
			return ctx.Err()
		}
	}
}
