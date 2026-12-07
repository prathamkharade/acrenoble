package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// ErrNotFound is returned by Memory for a key it does not hold.
var ErrNotFound = errors.New("storage: object not found")

// Memory is an in-process Store for tests: presigned URLs are "memory://<key>", and the test plays the
// client's PUT with PutBytes.
type Memory struct {
	mu   sync.Mutex
	objs map[string]memObj
}

type memObj struct {
	data []byte
	ct   string
}

func NewMemory() *Memory { return &Memory{objs: map[string]memObj{}} }

// PutBytes stands in for the client uploading to a presigned URL.
func (m *Memory) PutBytes(key string, data []byte, contentType string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objs[key] = memObj{data: append([]byte(nil), data...), ct: contentType}
}

// Has reports whether key is stored.
func (m *Memory) Has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.objs[key]
	return ok
}

// Len is the number of stored objects.
func (m *Memory) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.objs)
}

func (m *Memory) PresignPut(_ context.Context, key string, _ time.Duration) (string, error) {
	return "memory://" + key, nil
}

func (m *Memory) URL(_ context.Context, key string, public bool, _ time.Duration, downloadName string) (string, error) {
	u := "memory://" + key
	if public {
		u += "?public=1"
	} else if downloadName != "" {
		u += "?download=" + sanitize(downloadName)
	}
	return u, nil
}

func (m *Memory) Stat(_ context.Context, key string) (ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objs[key]
	if !ok {
		return ObjectInfo{}, ErrNotFound
	}
	return ObjectInfo{Size: int64(len(o.data)), ContentType: o.ct}, nil
}

func (m *Memory) Download(_ context.Context, key, path string) error {
	m.mu.Lock()
	o, ok := m.objs[key]
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	return os.WriteFile(path, o.data, 0o600)
}

func (m *Memory) UploadFile(_ context.Context, key, path string, o PutOpts) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	m.PutBytes(key, b, o.ContentType)
	return int64(len(b)), nil
}

func (m *Memory) Put(_ context.Context, key string, r io.Reader, _ int64, o PutOpts) error {
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		return err
	}
	m.PutBytes(key, buf.Bytes(), o.ContentType)
	return nil
}

func (m *Memory) Delete(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.objs, k)
	}
	return nil
}

func (m *Memory) EnsureBucket(context.Context) error { return nil }
