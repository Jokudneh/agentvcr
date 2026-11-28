package cassette

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// ErrNotFound is returned by ReplayIndex when no recorded entry matches a request fingerprint.
var ErrNotFound = errors.New("no matching cassette entry found")

// Writer safely appends Entry records to a JSONL cassette file across concurrent requests.
type Writer struct {
	mu   sync.Mutex
	file *os.File
	seq  int
}

// OpenWriter opens or creates a JSONL cassette file for recording.
// When overwrite is true, existing file contents are truncated.
func OpenWriter(path string, overwrite bool) (*Writer, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create cassette dir: %w", err)
		}
	}
	flags := os.O_CREATE | os.O_WRONLY
	if overwrite {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open cassette %q: %w", path, err)
	}
	return &Writer{file: f}, nil
}

// Append assigns a monotonic sequence number and persists entry as a single JSONL line.
func (w *Writer) Append(entry Entry) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.seq++
	entry.SchemaVersion = SchemaVersion
	entry.Sequence = w.seq

	raw, err := json.Marshal(entry)
	if err != nil {
		return 0, fmt.Errorf("marshal cassette entry: %w", err)
	}
	raw = append(raw, '\n')
	if _, err := w.file.Write(raw); err != nil {
		return 0, fmt.Errorf("write cassette entry: %w", err)
	}
	return entry.Sequence, nil
}

// Close flushes and closes the underlying file handle.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// LoadAll reads every Entry from a JSONL cassette file in recorded order.
func LoadAll(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open cassette %q: %w", path, err)
	}
	defer f.Close()

	var entries []Entry
	scanner := bufio.NewScanner(f)
	// Support large LLM context windows up to 16 MiB per cassette record.
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("parse cassette %q line %d: %w", path, lineNo, err)
		}
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan cassette %q: %w", path, err)
	}
	return entries, nil
}

// ReplayIndex serves recorded entries by fingerprint in exact FIFO sequence order.
// When a fingerprint was recorded multiple times (e.g., retries or repeated prompts),
// sequential lookups return each recorded response in order.
type ReplayIndex struct {
	mu      sync.Mutex
	buckets map[string][]Entry
	cursors map[string]int
	loop    bool
	total   int
}

// NewReplayIndex builds an indexed lookup table from recorded cassette entries.
// If loop is true, lookups past the final entry for a fingerprint repeat the last entry.
func NewReplayIndex(entries []Entry, loop bool) *ReplayIndex {
	idx := &ReplayIndex{
		buckets: make(map[string][]Entry, len(entries)),
		cursors: make(map[string]int, len(entries)),
		loop:    loop,
		total:   len(entries),
	}
	for _, e := range entries {
		idx.buckets[e.Fingerprint] = append(idx.buckets[e.Fingerprint], e)
	}
	return idx
}

// Total returns the number of loaded entries.
func (idx *ReplayIndex) Total() int {
	return idx.total
}

// Lookup returns the next recorded Entry matching fingerprint.
func (idx *ReplayIndex) Lookup(fingerprint string) (Entry, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	list := idx.buckets[fingerprint]
	if len(list) == 0 {
		return Entry{}, ErrNotFound
	}
	pos := idx.cursors[fingerprint]
	if pos >= len(list) {
		if !idx.loop {
			return Entry{}, fmt.Errorf("%w: fingerprint %s exhausted (%d/%d)", ErrNotFound, fingerprint, pos, len(list))
		}
		return list[len(list)-1], nil
	}
	idx.cursors[fingerprint] = pos + 1
	return list[pos], nil
}
