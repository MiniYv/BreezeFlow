package store

import (
	"encoding/binary"
	"encoding/json"
	"strings"

	bolt "go.etcd.io/bbolt"

	"obrt/internal/model"
	"obrt/internal/onebot/msgparse"
)

var bucketForwards = []byte("forwards_v1")

func forwardReferences(payload json.RawMessage) []string {
	var body struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(payload, &body) != nil {
		return nil
	}
	elements, err := msgparse.ParseMessage(body.Message, false)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var refs []string
	for _, el := range elements {
		ref := strings.TrimSpace(el.FileID)
		if el.Type == model.ElemForward && ref != "" && !seen[ref] && len(ref) <= bolt.MaxKeySize {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	return refs
}

func forwardIndexKey(rec model.MessageRecord) []byte {
	var key [12]byte
	binary.BigEndian.PutUint64(key[:8], uint64(rec.Time)^(uint64(1)<<63))
	binary.BigEndian.PutUint32(key[8:], uint32(rec.MessageID))
	return key[:]
}

func addForwardIndex(tx *bolt.Tx, rec model.MessageRecord) error {
	if rec.ServerMsgID == "" || (rec.GroupID <= 0 && rec.PeerID <= 0) {
		return nil
	}
	for _, ref := range forwardReferences(rec.Payload) {
		bucket, err := tx.Bucket(bucketForwards).CreateBucketIfNotExists([]byte(ref))
		if err != nil {
			return err
		}
		if err := bucket.Put(forwardIndexKey(rec), keyOf(rec.MessageID)); err != nil {
			return err
		}
	}
	return nil
}

func removeForwardIndex(tx *bolt.Tx, rec model.MessageRecord) error {
	root := tx.Bucket(bucketForwards)
	for _, ref := range forwardReferences(rec.Payload) {
		bucket := root.Bucket([]byte(ref))
		if bucket == nil {
			continue
		}
		if err := bucket.Delete(forwardIndexKey(rec)); err != nil {
			return err
		}
		if key, _ := bucket.Cursor().First(); key == nil {
			if err := root.DeleteBucket([]byte(ref)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Old databases are indexed once at open, never by an individual lookup.
func initForwardIndex(tx *bolt.Tx) error {
	if tx.Bucket(bucketForwards) != nil {
		return nil
	}
	if _, err := tx.CreateBucket(bucketForwards); err != nil {
		return err
	}
	return tx.Bucket(bucketMessages).ForEach(func(_, raw []byte) error {
		var rec model.MessageRecord
		if json.Unmarshal(raw, &rec) != nil {
			return nil
		}
		return addForwardIndex(tx, rec)
	})
}

// GetForward selects the newest usable source without scanning unrelated messages.
func (b *Bolt) GetForward(reference string) (model.MessageRecord, error) {
	var rec model.MessageRecord
	err := b.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(bucketForwards).Bucket([]byte(strings.TrimSpace(reference)))
		if bucket == nil {
			return ErrNotFound
		}
		_, key := bucket.Cursor().Last()
		if key == nil {
			return ErrNotFound
		}
		raw := tx.Bucket(bucketMessages).Get(key)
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
