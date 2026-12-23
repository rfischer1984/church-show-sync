package server

// Which files exist, who may use them, and storage use.

import "encoding/json"

// blobsUnusable gives the hashes this user can't use: they neither uploaded them (for this
// app) nor can see a live item that uses them. One query for any number of hashes.
func blobsUnusable(c *Conn, userID ID, app Name, hashes []BlobHash) ([]BlobHash, error) {
	out := []BlobHash{}
	if len(hashes) == 0 {
		return out, nil
	}
	list, err := json.Marshal(hashes)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query(`SELECT j.value FROM json_each(?1) j
         WHERE NOT EXISTS(SELECT 1 FROM blob_grants g WHERE g.hash = j.value AND g.user_id = ?2 AND g.app = ?3)
           AND NOT EXISTS(SELECT 1 FROM record_refs r JOIN members m ON m.space_id = r.space_id AND m.user_id = ?2
                          WHERE r.hash = j.value AND r.app = ?3)
         ORDER BY j.value`, string(list), userID, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h BlobHash
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// blobsReadable: downloads may also use a Church Show Team Library grant. Personal sync
// writes keep using blobsUnusable, so reading a team's file never grants personal attach
// rights.
func blobsReadable(c *Conn, userID ID, app Name, hash BlobHash) (bool, error) {
	missing, err := blobsUnusable(c, userID, app, []BlobHash{hash})
	if err != nil {
		return false, err
	}
	if len(missing) == 0 {
		return true, nil
	}
	if app != "churchshow" {
		return false, nil
	}
	return teamServicesAssetReadable(c, userID, hash)
}

func blobsHasGrant(c *Conn, userID ID, app Name, hash BlobHash) (bool, error) {
	var ok bool
	err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM blob_grants WHERE hash = ?1 AND user_id = ?2 AND app = ?3)", hash, userID, app).Scan(&ok)
	return ok, err
}

func blobsSize(c *Conn, hash BlobHash) (*uint64, error) {
	var n int64
	err := c.QueryRow("SELECT size FROM blobs WHERE hash = ?1", hash).Scan(&n)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	u := uint64(n)
	return &u, nil
}

// BlobInfo is one file's size and upload time.
type BlobInfo struct {
	Hash  BlobHash
	Size  uint64
	Added int64
}

// blobsInfo gives the size and upload time (Unix seconds) of each of hashes this user may
// read, in order. Files they can't read, or the server doesn't have, are left out, so the
// answer reveals nothing about them.
func blobsInfo(c *Conn, userID ID, app Name, hashes []BlobHash) ([]BlobInfo, error) {
	out := []BlobInfo{}
	if len(hashes) == 0 {
		return out, nil
	}
	unusable, err := blobsUnusable(c, userID, app, hashes)
	if err != nil {
		return nil, err
	}
	denied := map[BlobHash]bool{}
	for _, h := range unusable {
		// Only Church Show reads files through a team (blobsReadable).
		ok := false
		if app == "churchshow" {
			if ok, err = teamServicesAssetReadable(c, userID, h); err != nil {
				return nil, err
			}
		}
		denied[h] = !ok
	}
	list, err := json.Marshal(hashes)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query("SELECT hash, size, created FROM blobs WHERE hash IN (SELECT value FROM json_each(?1))", string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type stat struct{ size, created int64 }
	stats := map[BlobHash]stat{}
	for rows.Next() {
		var h BlobHash
		var st stat
		if err := rows.Scan(&h, &st.size, &st.created); err != nil {
			return nil, err
		}
		stats[h] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, h := range hashes {
		st, found := stats[h]
		if found && !denied[h] {
			out = append(out, BlobInfo{h, uint64(max(st.size, 0)), st.created})
		}
	}
	return out, nil
}

// blobsStorageUsed is the bytes this user is charged for: files they uploaded, plus item
// bodies in spaces they own.
func blobsStorageUsed(c *Conn, userID ID) (uint64, error) {
	var n int64
	err := c.QueryRow(`SELECT (SELECT COALESCE(SUM(b.size), 0) FROM blobs b WHERE b.hash IN (SELECT hash FROM blob_grants WHERE user_id = ?1))
              + (SELECT COALESCE(SUM(LENGTH(CAST(r.body AS BLOB))), 0) FROM records r JOIN spaces s ON s.id = r.space_id WHERE s.owner_id = ?1 AND r.deleted = 0)`, userID).Scan(&n)
	return uint64(max(n, 0)), err
}

// blobsRoom is the bytes left for this user, or nil when they have no limit.
func blobsRoom(c *Conn, userID ID, quota *uint64) (*uint64, error) {
	if quota == nil {
		return nil, nil
	}
	used, err := blobsStorageUsed(c, userID)
	if err != nil {
		return nil, err
	}
	left := uint64(0)
	if *quota > used {
		left = *quota - used
	}
	return &left, nil
}

// blobsUploadRoom is checked before an upload: is it already theirs (free to re-upload), and
// how much room is left.
func blobsUploadRoom(c *Conn, userID ID, app Name, hash BlobHash, quota *uint64) (*uint64, error) {
	has, err := blobsHasGrant(c, userID, app, hash)
	if err != nil || has {
		return nil, err
	}
	return blobsRoom(c, userID, quota)
}

// blobsUploadedSize is the size of a file this user uploaded, if they did.
func blobsUploadedSize(c *Conn, userID ID, app Name, hash BlobHash) (*uint64, error) {
	has, err := blobsHasGrant(c, userID, app, hash)
	if err != nil || !has {
		return nil, err
	}
	return blobsSize(c, hash)
}

// blobsAdd records an upload the server has checked and stored. False when it would go over
// quota; the check and the grant happen together, so parallel uploads can't both slip in.
func blobsAdd(c *Conn, userID ID, app Name, hash BlobHash, size uint64, quota *uint64) (bool, error) {
	var added bool
	err := c.Tx(true, func() error {
		var err error
		added, err = blobsAddIn(c, userID, app, hash, size, quota)
		return err
	})
	return added, err
}

func blobsAddIn(c *Conn, userID ID, app Name, hash BlobHash, size uint64, quota *uint64) (bool, error) {
	has, err := blobsHasGrant(c, userID, app, hash)
	if err != nil {
		return false, err
	}
	if !has {
		room, err := blobsRoom(c, userID, quota)
		if err != nil {
			return false, err
		}
		if room != nil && size > *room {
			return false, nil
		}
		if _, err := c.Exec("INSERT OR IGNORE INTO blobs(hash, size, created) VALUES(?1, ?2, ?3)", hash, int64(size), now()); err != nil {
			return false, err
		}
		if _, err := c.Exec("INSERT INTO blob_grants(hash, user_id, app) VALUES(?1, ?2, ?3)", hash, userID, app); err != nil {
			return false, err
		}
	}
	return true, nil
}
