package uploads

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
)

// Blobs keeps sealed chunks on disk: <dir>/<tenant>/<upload>/<n>, each one
// AES-256-GCM under the field key, bound to its tenant, upload and number.
type Blobs struct {
	dir string
	key []byte
}

// NewBlobs returns Blobs under dir, which it creates (owner only).
func NewBlobs(dir string, key []byte) (*Blobs, error) {
	if dir == "" || len(key) != 32 {
		return nil, ErrInternal
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, ErrInternal
	}
	return &Blobs{dir: dir, key: append([]byte(nil), key...)}, nil
}

// ChunkAAD binds a sealed chunk to its place.
func ChunkAAD(tenantID, id string, n int) []byte {
	return []byte("uploads.chunk:" + tenantID + ":" + id + ":" + strconv.Itoa(n))
}

func (b *Blobs) path(tenantID, id string, n int) (string, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || n < 0 {
		return "", ErrInvalid
	}
	return filepath.Join(b.dir, tenantID, id, strconv.Itoa(n)), nil
}

// Put seals and writes chunk n, replacing one already there.
func (b *Blobs) Put(tenantID, id string, n int, data []byte) error {
	p, err := b.path(tenantID, id, n)
	if err != nil {
		return err
	}
	sealed, err := fieldcrypt.Seal(b.key, data, ChunkAAD(tenantID, id, n))
	if err != nil {
		return ErrInternal
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return ErrInternal
	}
	tmp := p + ".part"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return ErrInternal
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return ErrInternal
	}
	return nil
}

// Get reads and opens chunk n.
func (b *Blobs) Get(tenantID, id string, n int) ([]byte, error) {
	p, err := b.path(tenantID, id, n)
	if err != nil {
		return nil, err
	}
	sealed, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, ErrInternal
	}
	plain, err := fieldcrypt.Open(b.key, sealed, ChunkAAD(tenantID, id, n))
	if err != nil {
		return nil, ErrInternal
	}
	return plain, nil
}

// Remove deletes every chunk of one upload (a refused or abandoned one).
func (b *Blobs) Remove(tenantID, id string) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return ErrInvalid
	}
	if err := os.RemoveAll(filepath.Join(b.dir, tenantID, id)); err != nil {
		return ErrInternal
	}
	return nil
}

// reader streams an upload's chunks in order, opening each as it goes.
type reader struct {
	b          *Blobs
	tenant, id string
	n, total   int
	buf        []byte
}

func (r *reader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.n >= r.total {
			return 0, io.EOF
		}
		c, err := r.b.Get(r.tenant, r.id, r.n)
		if err != nil {
			return 0, err
		}
		r.buf, r.n = c, r.n+1
	}
	k := copy(p, r.buf)
	r.buf = r.buf[k:]
	return k, nil
}

func (r *reader) Close() error { r.buf = nil; return nil }
