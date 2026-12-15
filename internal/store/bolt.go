package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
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
	bucketOrder    = []byte("order")
	keyIdentity    = []byte("identity")
	keyOrderNext   = []byte("order_next")
	keyOrderCount  = []byte("order_count")
)

// maxStoredMessages caps the retained message window. History queries pull from
// QQ's native history, so the local store only serves message_id -> record
// lookup, echo pairing and forward sources, all of which need recent messages.
// It is a var so tests can lower it to exercise eviction quickly.
var maxStoredMessages = 10000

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
		if _, e := tx.CreateBucketIfNotExists(bucketOrder); e != nil {
			return e
		}
		return initForwardIndex(tx)
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: init buckets: %w", err)
	}
	b := &Bolt{db: db, path: path}
	if err := b.maintain(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: maintain: %w", err)
	}
	return b, nil
}

func (b *Bolt) Path() string { return b.path }

func keyOf(id int32) []byte {
	var k [4]byte
	binary.BigEndian.PutUint32(k[:], uint32(id))
	return k[:]
}

// maintain bounds a pre-existing overgrown database. It assigns insertion order
// to records stored before the cap existed, prunes the tail, and compacts so the
// file (and its memory map) shrink back to the live window.
func (b *Bolt) maintain() error {
	if err := b.migrateOrder(); err != nil {
		return err
	}
	trimmed, err := b.trimToCap()
	if err != nil {
		return err
	}
	if trimmed {
		// bbolt only grows: deleted pages are reused, never returned to the OS.
		// A database that was once over the cap needs one compaction to shrink.
		return b.compact()
	}
	return nil
}

// compact rewrites the database to a fresh file and swaps it in, returning the
// freed pages to the OS so the memory map shrinks back to the live window.
func (b *Bolt) compact() error {
	src := b.db
	tmp := b.path + ".compact"
	dst, err := bolt.Open(tmp, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return err
	}
	if err := bolt.Compact(dst, src, 1<<20); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := src.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, b.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	reopened, err := bolt.Open(b.path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return err
	}
	b.db = reopened
	return nil
}

// migrateOrder gives insertion order to records that predate the cap. The order
// is key-sorted (arbitrary but stable); new writes append after it. Without it,
// eviction would only see newly written records and prune those first.
func (b *Bolt) migrateOrder() error {
	var need bool
	if err := b.db.View(func(tx *bolt.Tx) error {
		need = tx.Bucket(bucketOrder).Stats().KeyN == 0 && tx.Bucket(bucketMessages).Stats().KeyN > 0
		return nil
	}); err != nil {
		return err
	}
	if !need {
		return nil
	}
	return b.db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		order := tx.Bucket(bucketOrder)
		next := uint64(1)
		if raw := meta.Get(keyOrderNext); len(raw) == 8 {
			next = binary.BigEndian.Uint64(raw)
		}
		var buf [8]byte
		var count uint64
		if err := tx.Bucket(bucketMessages).ForEach(func(k, _ []byte) error {
			binary.BigEndian.PutUint64(buf[:], next)
			if err := order.Put(buf[:], k); err != nil {
				return err
			}
			next++
			count++
			return nil
		}); err != nil {
			return err
		}
		binary.BigEndian.PutUint64(buf[:], next)
		if err := meta.Put(keyOrderNext, buf[:]); err != nil {
			return err
		}
		binary.BigEndian.PutUint64(buf[:], count)
		return meta.Put(keyOrderCount, buf[:])
	})
}

// orderCount reads the live-message count tracked in the meta bucket. Bucket
// Stats() walks committed pages, which is stale inside a write transaction, so
// eviction keeps its own counter instead.
func orderCount(tx *bolt.Tx) uint64 {
	if raw := tx.Bucket(bucketMeta).Get(keyOrderCount); len(raw) == 8 {
		return binary.BigEndian.Uint64(raw)
	}
	return 0
}

func setOrderCount(tx *bolt.Tx, n uint64) error {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], n)
	return tx.Bucket(bucketMeta).Put(keyOrderCount, buf[:])
}

// trimBatch bounds a single trim transaction so a large legacy database is not
// rewritten in one giant write transaction.
const trimBatch = 1000

// trimToCap deletes the oldest records until the store is at or under the cap.
// It reports whether anything was deleted so the caller can compact once.
func (b *Bolt) trimToCap() (bool, error) {
	trimmed := false
	for {
		var count uint64
		if err := b.db.View(func(tx *bolt.Tx) error {
			count = orderCount(tx)
			return nil
		}); err != nil {
			return trimmed, err
		}
		if count <= uint64(maxStoredMessages) {
			return trimmed, nil
		}
		progress := false
		err := b.db.Update(func(tx *bolt.Tx) error {
			order := tx.Bucket(bucketOrder)
			c := order.Cursor()
			cur := orderCount(tx)
			for i := 0; i < trimBatch && cur > uint64(maxStoredMessages); i++ {
				k, v := c.First()
				if k == nil {
					return nil
				}
				var id int32
				if len(v) == 4 {
					id = int32(binary.BigEndian.Uint32(v))
				}
				if id != 0 {
					if err := b.deleteMessageTx(tx, id); err != nil && !errors.Is(err, ErrNotFound) {
						return err
					}
					progress = true
				}
				if err := order.Delete(k); err != nil {
					return err
				}
				cur--
			}
			return setOrderCount(tx, cur)
		})
		if err != nil {
			return trimmed, err
		}
		if !progress {
			return trimmed, nil
		}
		trimmed = true
	}
}

// nextOrder returns the next insertion order value and advances the persisted
// cursor.
func nextOrder(tx *bolt.Tx) uint64 {
	meta := tx.Bucket(bucketMeta)
	next := uint64(1)
	if raw := meta.Get(keyOrderNext); len(raw) == 8 {
		next = binary.BigEndian.Uint64(raw)
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], next+1)
	_ = meta.Put(keyOrderNext, buf[:])
	return next
}

// addOrder records one new message in insertion order so eviction removes the
// oldest first.
func addOrder(tx *bolt.Tx, id int32) error {
	n := nextOrder(tx)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], n)
	if err := tx.Bucket(bucketOrder).Put(buf[:], keyOf(id)); err != nil {
		return err
	}
	return setOrderCount(tx, orderCount(tx)+1)
}

// evictOld drops the oldest records while the store exceeds the cap. It runs
// inside PutMessage, so it deletes one entry for every new message at the cap.
func (b *Bolt) evictOld(tx *bolt.Tx) error {
	order := tx.Bucket(bucketOrder)
	cur := orderCount(tx)
	for cur > uint64(maxStoredMessages) {
		k, v := order.Cursor().First()
		if k == nil {
			return setOrderCount(tx, cur)
		}
		var id int32
		if len(v) == 4 {
			id = int32(binary.BigEndian.Uint32(v))
		}
		if id != 0 {
			if err := b.deleteMessageTx(tx, id); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if err := order.Delete(k); err != nil {
			return err
		}
		cur--
	}
	return setOrderCount(tx, cur)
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
		k := keyOf(rec.MessageID)
		isNew := messages.Get(k) == nil
		if !isNew {
			var old model.MessageRecord
			if json.Unmarshal(messages.Get(k), &old) == nil {
				if err := removeForwardIndex(tx, old); err != nil {
					return err
				}
			}
		}
		if err := messages.Put(k, raw); err != nil {
			return err
		}
		if err := addForwardIndex(tx, rec); err != nil {
			return err
		}
		if isNew {
			if err := addOrder(tx, rec.MessageID); err != nil {
				return err
			}
			return b.evictOld(tx)
		}
		return nil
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

// deleteMessageTx removes one record and its forward index inside a transaction.
func (b *Bolt) deleteMessageTx(tx *bolt.Tx, id int32) error {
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
}

func (b *Bolt) DeleteMessage(id int32) error {
	return b.db.Update(func(tx *bolt.Tx) error {
		if err := b.deleteMessageTx(tx, id); err != nil {
			return err
		}
		// Drop the insertion-order entry so the live count stays consistent and
		// a later eviction never revisits a stale slot. Recall is rare, so a
		// linear scan over the bounded order bucket is cheap.
		order := tx.Bucket(bucketOrder)
		want := keyOf(id)
		c := order.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if len(v) == 4 && v[0] == want[0] && v[1] == want[1] && v[2] == want[2] && v[3] == want[3] {
				if err := order.Delete(k); err != nil {
					return err
				}
				return setOrderCount(tx, orderCount(tx)-1)
			}
		}
		return nil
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
