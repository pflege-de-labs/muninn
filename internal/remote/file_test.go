package remote

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/remote/remotetest"
)

func TestFile(t *testing.T) {
	s, err := Open(context.Background(), "file://"+t.TempDir(), S3Config{})
	if err != nil {
		t.Fatal(err)
	}
	remotetest.Run(t, s)
}

func TestFileIgnoresTemp(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(context.Background(), "file://"+dir, S3Config{})
	if err := s.Put(context.Background(), "a/k", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "k.tmp-abc"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(context.Background(), "a/")
	if err != nil || !reflect.DeepEqual(got, []string{"a/k"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestOpenRejectsScheme(t *testing.T) {
	if _, err := Open(context.Background(), "http://x", S3Config{}); err == nil {
		t.Fatal("want error")
	}
}
