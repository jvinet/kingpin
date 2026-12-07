package tui

import (
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/pinpredict/kingpin/internal/harness"
)

// feed reads the events a run's events.jsonl holds past what it read last.
// A line the loop is still writing is kept until its newline arrives.
type feed struct {
	path    string
	off     int64
	partial []byte
}

// read returns the events added since the last read.
func (f *feed) read() ([]harness.Event, error) {
	fh, err := os.Open(f.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	if _, err := fh.Seek(f.off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(fh)
	if err != nil {
		return nil, err
	}
	f.off += int64(len(data))
	data = append(f.partial, data...)
	i := bytes.LastIndexByte(data, '\n')
	f.partial = append([]byte(nil), data[i+1:]...)
	var out []harness.Event
	for _, l := range bytes.Split(data[:max(i, 0)], []byte("\n")) {
		var e harness.Event
		if json.Unmarshal(l, &e) == nil && e.Kind != "" {
			out = append(out, e)
		}
	}
	return out, nil
}
