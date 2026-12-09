package store

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"

	"obrt/internal/model"
)

var (
	bucketMessages = []byte("messages")
	bucketMeta     = []byte("meta")
	keyIdentity    = []byte("identity")
)

type Bolt struct {
	db   *bolt.DB
	path string
}

func Open(path string) (*Bolt, error) {
	if path == "" {
		return nil, fmt.Errorf("store: empty path")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("store: create dir: %w", err)
		}
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		if _, e := tx.CreateBucketIfNotExists(bucketMessages); e != nil {
			return e
		}
		if _, e := tx.CreateBucketIfNotExists(bucketMeta); e != nil {
			return e
		}
		return initForwardIndex(tx)
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: init buckets: %w", err)
	}
	return &Bolt{db: db, path: path}, nil
}

func (b *Bolt) Path() string { return b.path }

func keyOf(id int32) []byte {
	var k [4]byte
	binary.BigEndian.PutUint32(k[:], uint32(id))
	return k[:]
}

func (b *Bolt) PutMessage(rec model.MessageRecord) error {
	if err := checkRecord(rec); err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("store: marshal record: %w", err)
	}
	return b.db.Update(func(tx *bolt.Tx) error {
		messages := tx.Bucket(bucketMessages)
		if previous := messages.Get(keyOf(rec.MessageID)); previous != nil {
			var old model.MessageRecord
			if json.Unmarshal(previous, &old) == nil {
				if err := removeForwardIndex(tx, old); err != nil {
					return err
				}
			}
		}
		if err := messages.Put(keyOf(rec.MessageID), raw); err != nil {
			return err
		}
		return addForwardIndex(tx, rec)
	})
}

func (b *Bolt) GetMessage(id int32) (model.MessageRecord, error) {
	var rec model.MessageRecord
	err := b.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketMessages).Get(keyOf(id))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &rec)
	})
	if err != nil {
		return model.MessageRecord{}, err
	}
	return rec, nil
}

func (b *Bolt) DeleteMessage(id int32) error {
	return b.db.Update(func(tx *bolt.Tx) error {
		bk := tx.Bucket(bucketMessages)
		k := keyOf(id)
		raw := bk.Get(k)
		if raw == nil {
			return ErrNotFound
		}
		var rec model.MessageRecord
		if json.Unmarshal(raw, &rec) == nil {
			if err := removeForwardIndex(tx, rec); err != nil {
				return err
			}
		}
		return bk.Delete(k)
	})
}

func (b *Bolt) MessageCount() (int, error) {
	n := 0
	err := b.db.View(func(tx *bolt.Tx) error {
		n = tx.Bucket(bucketMessages).Stats().KeyN
		return nil
	})
	return n, err
}

func (b *Bolt) SetIdentity(id Identity) error {
	raw, err := json.Marshal(id)
	if err != nil {
		return fmt.Errorf("store: marshal identity: %w", err)
	}
	return b.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketMeta).Put(keyIdentity, raw)
	})
}

func (b *Bolt) Identity() (Identity, error) {
	var id Identity
	err := b.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketMeta).Get(keyIdentity)
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &id)
	})
	return id, err
}

func (b *Bolt) Close() error {
	if b == nil || b.db == nil {
		return nil
	}
	return b.db.Close()
}
