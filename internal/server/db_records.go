package server

// Synced items: reading changes and applying pushed edits.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
)

const recordCols = "id, space_id, kind, rev, seq, deleted, name, body, blob, refs, modified_by, modified_device, modified_at"

func scanRecord(r scanner) (Record, error) {
	var rec Record
	var body, blob sql.NullString
	var refs string
	err := r.Scan(&rec.ID, &rec.Space, &rec.Kind, &rec.Rev, &rec.Seq, &rec.Deleted, &rec.Name, &body, &blob, &refs, &rec.ModifiedBy, &rec.ModifiedDevice, &rec.ModifiedAt)
	if err != nil {
		return rec, err
	}
	if body.Valid {
		b := RawBody(body.String)
		rec.Body = &b
	}
	if blob.Valid {
		h := BlobHash(blob.String)
		rec.Blob = &h
	}
	rec.Refs = []BlobHash{}
	if err := json.Unmarshal([]byte(refs), &rec.Refs); err != nil {
		return rec, fmt.Errorf("record refs aren't JSON: %w", err)
	}
	if rec.Refs == nil {
		rec.Refs = []BlobHash{}
	}
	return rec, nil
}

func queryRecords(c *Conn, q string, args ...any) ([]Record, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func queryRecord(c *Conn, q string, args ...any) (*Record, error) {
	r, err := scanRecord(c.QueryRow(q, args...))
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &r, nil
}

func recordsRecord(c *Conn, app Name, space, id ID) (*Record, error) {
	return queryRecord(c, "SELECT "+recordCols+" FROM records WHERE app = ?1 AND space_id = ?2 AND id = ?3", app, space, id)
}

// recordsChanges gives the changes in one space after since. nil when the user isn't a member.
func recordsChanges(c *Conn, userID ID, app Name, space ID, since int64, limit int) (*Changes, error) {
	role, err := spacesRole(c, userID, space)
	if err != nil || role == nil {
		return nil, err
	}
	changes, err := queryRecords(c, "SELECT "+recordCols+" FROM records WHERE app = ?1 AND space_id = ?2 AND seq > ?3 ORDER BY seq LIMIT ?4", app, space, since, int64(limit)+1)
	if err != nil {
		return nil, err
	}
	more := len(changes) > limit
	if more {
		changes = changes[:limit]
	}
	var upto int64
	if more {
		upto = since
		if len(changes) > 0 {
			upto = changes[len(changes)-1].Seq
		}
	} else {
		cur, err := currentSeq(c)
		if err != nil {
			return nil, err
		}
		upto = max(cur, since)
	}
	epoch, err := dbEpoch(c)
	if err != nil {
		return nil, err
	}
	return &Changes{Epoch: epoch, Space: space, Changes: changes, Upto: upto, More: more}, nil
}

// storageUse is the storage each space owner uses, worked out once per push and kept up to
// date as its ops apply, so a push of many ops doesn't add up every owner's files and bodies
// again for each one. Usage that changes outside the push meanwhile (an upload) isn't seen
// until the next push.
type storageUse struct {
	used   map[ID]uint64 // by owner; missing: not worked out yet
	owners map[ID]ID     // space → owner
}

func newStorageUse() *storageUse {
	return &storageUse{used: map[ID]uint64{}, owners: map[ID]ID{}}
}

func (u *storageUse) owner(c *Conn, space ID) (ID, error) {
	if o, ok := u.owners[space]; ok {
		return o, nil
	}
	var o ID
	if err := c.QueryRow("SELECT owner_id FROM spaces WHERE id = ?1", space).Scan(&o); err != nil {
		return "", err
	}
	u.owners[space] = o
	return o, nil
}

func (u *storageUse) of(c *Conn, owner ID) (uint64, error) {
	if n, ok := u.used[owner]; ok {
		return n, nil
	}
	n, err := blobsStorageUsed(c, owner)
	if err == nil {
		u.used[owner] = n
	}
	return n, err
}

// applied keeps the owner's total right after an op wrote a record: its live body replaces
// the old one. When the write was also mirrored into a shared folder, the total is worked
// out again next time.
func (u *storageUse) applied(c *Conn, space ID, old *Record, op *ValidOp, mirrored bool) error {
	if len(u.used) == 0 {
		return nil
	}
	owner, err := u.owner(c, space)
	if err != nil {
		return err
	}
	n, ok := u.used[owner]
	if !ok {
		return nil
	}
	if mirrored {
		delete(u.used, owner)
		return nil
	}
	if old != nil && !old.Deleted && old.Body != nil {
		n -= min(n, uint64(len(*old.Body)))
	}
	if op.Content.Kind == contentBody {
		n += uint64(len(op.Content.Text))
	}
	u.used[owner] = n
	return nil
}

// recordsPush applies one edit in its own transaction. Bodies count against the space
// owner's quota. Also returns the spaces it changed: none unless it was applied.
func recordsPush(c *Conn, s *Session, op *ValidOp, quota *uint64, use *storageUse) (OpResult, []ID, error) {
	var res OpResult
	var changed []ID
	cached := maps.Clone(use.used)
	err := c.Tx(true, func() error {
		var err error
		res, changed, err = recordsPushIn(c, s, op, quota, use)
		return err
	})
	if err != nil {
		use.used, changed = cached, nil // rolled back: nothing changed
	}
	return res, changed, err
}

// recordsPushIn applies a sync edit.
func recordsPushIn(c *Conn, s *Session, op *ValidOp, quota *uint64, use *storageUse) (OpResult, []ID, error) {
	share, err := sharesIsShareSpace(c, op.Space)
	if err != nil {
		return OpResult{}, nil, err
	}
	if share {
		return OpResult{OpID: op.OpID, Outcome: outcomeDenied(sharesReadOnly)}, nil, nil
	}
	digest := op.Digest()
	uid, app := s.User.ID, s.App
	role, err := spacesRole(c, uid, op.Space)
	if err != nil {
		return OpResult{}, nil, err
	}
	saved, err := recordsSaved(c, s, op.OpID)
	if err != nil {
		return OpResult{}, nil, err
	}
	existing, err := recordsRecord(c, app, op.Space, op.ID)
	if err != nil {
		return OpResult{}, nil, err
	}
	facts := Facts{Role: role, Existing: existing}
	if saved != nil {
		facts.Saved = saved
	}
	look := Lookups{
		Missing: func() ([]BlobHash, error) { return blobsUnusable(c, uid, app, op.Refs) },
		Room:    func() (*uint64, error) { return recordsOwnerRoom(c, op.Space, existing, quota, use) },
	}
	decision, err := decide(op, digest, &facts, look)
	if err != nil {
		return OpResult{}, nil, err
	}
	var outcome Outcome
	var changed []ID
	if decision.Kind == decisionApply {
		rev := decision.Rev
		seq, err := nextSeq(c)
		if err != nil {
			return OpResult{}, nil, err
		}
		if err := recordsWrite(c, s, op, rev, seq); err != nil {
			return OpResult{}, nil, err
		}
		if err := recordsSave(c, s, op, digest, Saved{Applied: true, Rev: rev, Seq: seq}); err != nil {
			return OpResult{}, nil, err
		}
		share, err := sharesMirror(c, s, op.Space, op.ID)
		if err != nil {
			return OpResult{}, nil, err
		}
		if err := use.applied(c, op.Space, existing, op, share != nil); err != nil {
			return OpResult{}, nil, err
		}
		changed = []ID{op.Space}
		if share != nil {
			changed = append(changed, *share)
		}
		outcome = outcomeOK(rev, seq)
	} else {
		outcome = decision.Outcome(existing)
		if decision.Kind == decisionConflict {
			if err := recordsSave(c, s, op, digest, Saved{}); err != nil {
				return OpResult{}, nil, err
			}
		}
	}
	return OpResult{OpID: op.OpID, Outcome: outcome}, changed, nil
}

// recordsSaved is the earlier result for this op_id, with the digest of the change it was for.
func recordsSaved(c *Conn, s *Session, opID ID) (*SavedOp, error) {
	var digest, saved string
	err := c.QueryRow("SELECT digest, saved FROM applied WHERE user_id = ?1 AND app = ?2 AND op_id = ?3", s.User.ID, s.App, opID).Scan(&digest, &saved)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	v, err := parseSaved(saved)
	if err != nil {
		return nil, fmt.Errorf("a saved op result is unreadable: %w", err)
	}
	return &SavedOp{Digest: digest, Saved: v}, nil
}

// recordsOwnerRoom is the room left for the space's owner, with the item's current body
// counted as free.
func recordsOwnerRoom(c *Conn, space ID, existing *Record, quota *uint64, use *storageUse) (*uint64, error) {
	if quota == nil {
		return nil, nil
	}
	var owner ID
	var ownerAdmin bool
	if err := c.QueryRow("SELECT s.owner_id, u.admin FROM spaces s JOIN users u ON u.id = s.owner_id WHERE s.id = ?1", space).Scan(&owner, &ownerAdmin); err != nil {
		return nil, err
	}
	use.owners[space] = owner
	if ownerAdmin {
		return nil, nil
	}
	var old uint64
	if existing != nil && existing.Body != nil {
		old = uint64(len(existing.Body.Canonical()))
	}
	used, err := use.of(c, owner)
	if err != nil {
		return nil, err
	}
	n := *quota - min(*quota, used) + old
	return &n, nil
}

func refsJSON(refs []BlobHash) string {
	if len(refs) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(refs)
	return string(b)
}

// recordsWrite writes a pushed edit as revision rev at seq; the body text is stored as sent.
func recordsWrite(c *Conn, s *Session, op *ValidOp, rev, seq int64) error {
	r := Record{ID: op.ID, Space: op.Space, Kind: op.Kind, Rev: rev, Seq: seq, Name: op.Name, Refs: op.Refs,
		ModifiedBy: s.User.Name, ModifiedDevice: s.DeviceName, ModifiedAt: now()}
	switch op.Content.Kind {
	case contentBody:
		body := RawBody(op.Content.Text)
		r.Body = &body
	case contentBlob:
		blob := op.Content.Blob
		r.Blob = &blob
	default:
		r.Deleted, r.Refs = true, nil
	}
	return recordsStore(c, s.App, &r)
}

func recordsSave(c *Conn, s *Session, op *ValidOp, digest string, saved Saved) error {
	_, err := c.Exec("INSERT INTO applied(user_id, app, op_id, digest, saved, created) VALUES(?1,?2,?3,?4,?5,?6)", s.User.ID, s.App, op.OpID, digest, saved.JSON(), now())
	return err
}

// recordsStore writes a whole record as given (rev and seq included, the body text as it
// is), with its file refs.
func recordsStore(c *Conn, app Name, r *Record) error {
	var body any
	if r.Body != nil {
		body = string(*r.Body)
	}
	_, err := c.Exec(`INSERT INTO records(app, space_id, id, kind, rev, seq, deleted, name, body, blob, refs, modified_by, modified_device, modified_at)
         VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14)
         ON CONFLICT(app, space_id, id) DO UPDATE SET kind=?4, rev=?5, seq=?6, deleted=?7, name=?8, body=?9, blob=?10,
            refs=?11, modified_by=?12, modified_device=?13, modified_at=?14`,
		app, r.Space, r.ID, r.Kind, r.Rev, r.Seq, sqlBool(r.Deleted), r.Name, body, nullable(r.Blob), refsJSON(r.Refs), r.ModifiedBy, r.ModifiedDevice, r.ModifiedAt)
	if err != nil {
		return err
	}
	if _, err := c.Exec("DELETE FROM record_refs WHERE app = ?1 AND space_id = ?2 AND record_id = ?3", app, r.Space, r.ID); err != nil {
		return err
	}
	for _, h := range r.Refs {
		if _, err := c.Exec("INSERT OR IGNORE INTO record_refs(app, space_id, record_id, hash) VALUES(?1, ?2, ?3, ?4)", app, r.Space, r.ID, h); err != nil {
			return err
		}
	}
	return nil
}
