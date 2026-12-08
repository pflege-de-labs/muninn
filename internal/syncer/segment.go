package syncer

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const segmentSuffix = ".jsonl.gz.age"

func SegmentKey(machine string, first, last int64) string {
	return fmt.Sprintf("ops/%s/%020d-%020d%s", machine, first, last, segmentSuffix)
}

// ParseSegmentKey accepts only keys SegmentKey would produce, so stray files in the remote are ignored.
func ParseSegmentKey(key string) (machine string, first, last int64, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 3 || parts[0] != "ops" || parts[1] == "" {
		return "", 0, 0, false
	}
	span, found := strings.CutSuffix(parts[2], segmentSuffix)
	if !found {
		return "", 0, 0, false
	}
	a, b, found := strings.Cut(span, "-")
	if !found {
		return "", 0, 0, false
	}
	first, errA := strconv.ParseInt(a, 10, 64)
	last, errB := strconv.ParseInt(b, 10, 64)
	if errA != nil || errB != nil || first < 1 || last < first || SegmentKey(parts[1], first, last) != key {
		return "", 0, 0, false
	}
	return parts[1], first, last, true
}

func encodeSegment(ops []store.Op, r age.Recipient) ([]byte, error) {
	var buf bytes.Buffer
	aw, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(aw)
	enc := json.NewEncoder(gz)
	for _, o := range ops {
		if err := enc.Encode(o); err != nil {
			return nil, err
		}
	}
	// Both closes flush trailers; a missed one yields a segment only other machines would find truncated.
	if err := gz.Close(); err != nil {
		return nil, err
	}
	if err := aw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeSegment(data []byte, id age.Identity) ([]store.Op, error) {
	ar, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(ar)
	if err != nil {
		return nil, err
	}
	// Decode until io.EOF, not More(): EOF only comes after the gzip checksum and age stream verified.
	dec := json.NewDecoder(gz)
	var ops []store.Op
	for {
		var o store.Op
		err := dec.Decode(&o)
		if errors.Is(err, io.EOF) {
			return ops, nil
		}
		if err != nil {
			return nil, err
		}
		ops = append(ops, o)
	}
}
