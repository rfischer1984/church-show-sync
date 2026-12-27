package server

// migrateShares makes this part of the database.
func migrateShares(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE share_spaces(
            owner_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
            space_id TEXT NOT NULL UNIQUE REFERENCES spaces(id) ON DELETE CASCADE);
         CREATE TABLE shared_folders(
            space_id TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
            source_id TEXT NOT NULL,
            PRIMARY KEY(space_id, source_id));`)
}

// Church Show media folders an admin shares from one account with other people
//.
//
// Each owner gets one shared space ("Shared by <name>") the first time one of their folders
// is shared. A shared folder is a copy of the owner's personal `mediafolder` record, with the
// same id, in that space. Whenever the original is pushed, the copy changes (or goes away) in
// the same transaction, so members see it in /v1/changes and can download the files it uses.
// Nobody pushes to the shared space directly.

const (
	sharesApp  = "churchshow"
	sharesKind = "mediafolder"
	// sharesAudio: Church Show's audio list is stored as a media folder with this id. It's
	// never shared.
	sharesAudio = "audio"
	// sharesReadOnly is why a push into a shared space is refused.
	sharesReadOnly = "shared folders change only when their owner changes the original folder"
)

func sharesIsShareSpace(c *Conn, space ID) (bool, error) {
	var ok bool
	err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM share_spaces WHERE space_id = ?1)", space).Scan(&ok)
	return ok, err
}

func sharesSpaceName(ownerName string) string {
	return "Shared by " + ownerName
}

// sharesOwnerPeople is everyone who sees this owner's shared folders, the owner included.
func sharesOwnerPeople(c *Conn, owner ID) ([]ID, error) {
	return queryAll(c, scanID, "SELECT m.user_id FROM members m JOIN share_spaces ss ON ss.space_id = m.space_id WHERE ss.owner_id = ?1", owner)
}

// sharesOwnerRenamed keeps the shared space's name in step when the owner's account is
// renamed.
func sharesOwnerRenamed(c *Conn, owner ID, name string) error {
	_, err := c.Exec("UPDATE spaces SET name = ?2 WHERE id = (SELECT space_id FROM share_spaces WHERE owner_id = ?1)", owner, sharesSpaceName(name))
	return err
}

// sharesMirror runs after a push to space/id: when that's a shared folder's original, brings
// its copy up to date, or removes the copy (and the share) when the original was deleted.
// sharesMirror copies a pushed folder change into the folder's share, and returns
// that share's space, or nil when the folder isn't shared.
func sharesMirror(c *Conn, s *Session, space, id ID) (*ID, error) {
	if s.App != sharesApp {
		return nil, nil
	}
	var share ID
	err := c.QueryRow(`SELECT f.space_id FROM spaces p
             JOIN share_spaces ss ON ss.owner_id = p.owner_id
             JOIN shared_folders f ON f.space_id = ss.space_id AND f.source_id = ?2
             WHERE p.id = ?1 AND p.kind = 'personal'`, space, id).Scan(&share)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	source, err := recordsRecord(c, s.App, space, id)
	if err != nil {
		return nil, err
	}
	if source != nil && !source.Deleted && source.Kind == sharesKind {
		return &share, sharesCopy(c, s.App, share, source)
	}
	if _, err := c.Exec("DELETE FROM shared_folders WHERE space_id = ?1 AND source_id = ?2", share, id); err != nil {
		return nil, err
	}
	return &share, sharesRemoveCopy(c, s.App, share, id, s.User.Name, s.DeviceName)
}

func sameRefs(a, b []BlobHash) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameBody(a, b *RawBody) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b || a.Canonical() == b.Canonical()
}

func sameBlob(a, b *BlobHash) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// sharesCopy puts source into the shared space under its own id. Nothing changes when the
// copy already matches, so sharing again doesn't make members download it again.
func sharesCopy(c *Conn, app Name, space ID, source *Record) error {
	existing, err := recordsRecord(c, app, space, source.ID)
	if err != nil {
		return err
	}
	if e := existing; e != nil && !e.Deleted && e.Kind == source.Kind && e.Name == source.Name && sameBody(e.Body, source.Body) && sameBlob(e.Blob, source.Blob) && sameRefs(e.Refs, source.Refs) {
		return nil
	}
	var rev int64 = 1
	if existing != nil {
		rev = existing.Rev + 1
	}
	seq, err := nextSeq(c)
	if err != nil {
		return err
	}
	cp := *source
	cp.Space, cp.Rev, cp.Seq = space, rev, seq
	if source.Body != nil {
		// The Rust server writes the body it read back: serde_json's round trip of the text.
		body := RawBody(source.Body.Canonical())
		cp.Body = &body
	}
	return recordsStore(c, app, &cp)
}

// sharesRemoveCopy marks the copy deleted (if there's a live one), which also ends file
// access through it.
func sharesRemoveCopy(c *Conn, app Name, space, id ID, by, device string) error {
	existing, err := recordsRecord(c, app, space, id)
	if err != nil || existing == nil || existing.Deleted {
		return err
	}
	seq, err := nextSeq(c)
	if err != nil {
		return err
	}
	gone := *existing
	gone.Rev, gone.Seq, gone.Deleted = existing.Rev+1, seq, true
	gone.Body, gone.Blob, gone.Refs = nil, nil, []BlobHash{}
	gone.ModifiedBy, gone.ModifiedDevice, gone.ModifiedAt = by, device, now()
	return recordsStore(c, app, &gone)
}

// Why an admin's sharing change can't be made as the answer the route gives.
var (
	refusedNoFolder  = apiErr(404, "That person has no media folder with that id. Pick one from their folder list.")
	refusedAudio     = apiErr(400, "The audio list can't be shared. Pick a media folder.")
	refusedNoShare   = apiErr(404, "There's no such share. Refresh the page.")
	refusedNotShared = apiErr(404, "That folder isn't shared any more. Refresh the page.")
	refusedOwner     = apiErr(400, "That person owns these folders. Pick someone else.")
	refusedNotMember = apiErr(404, "That person isn't in this share. Refresh the page.")
)

func sharesOwner(c *Conn, space ID) (*ID, error) {
	var owner ID
	err := c.QueryRow("SELECT owner_id FROM share_spaces WHERE space_id = ?1", space).Scan(&owner)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &owner, nil
}

func sharesPersonalSpace(c *Conn, owner ID) (*ID, error) {
	var id ID
	err := c.QueryRow("SELECT id FROM spaces WHERE kind = 'personal' AND owner_id = ?1", owner).Scan(&id)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &id, nil
}

const folderName = "COALESCE(NULLIF(r.name, ''), json_extract(r.body, '$.name'), r.id)"

func queryFolders(c *Conn, q string, args ...any) ([]FolderInfo, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderInfo{}
	for rows.Next() {
		var f FolderInfo
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// sharesFolders is the account's live media folders that can be shared (not the audio
// list), by name.
func sharesFolders(c *Conn, owner ID) ([]FolderInfo, error) {
	return queryFolders(c, `SELECT r.id, `+folderName+` FROM records r JOIN spaces s ON s.id = r.space_id AND s.kind = 'personal' AND s.owner_id = ?1
         WHERE r.app = ?2 AND r.kind = ?3 AND r.deleted = 0 AND r.id <> ?4
         ORDER BY 2 COLLATE NOCASE, r.id`, owner, sharesApp, sharesKind, sharesAudio)
}

func queryPeople(c *Conn, q string, args ...any) ([]Person, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Email); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// sharesList is every owner's shared space with its folders and members, by owner name.
func sharesList(c *Conn) ([]ShareInfo, error) {
	rows, err := c.Query(`SELECT ss.space_id, u.id, u.name, u.email FROM share_spaces ss JOIN users u ON u.id = ss.owner_id
         ORDER BY u.name COLLATE NOCASE, u.email`)
	if err != nil {
		return nil, err
	}
	out := []ShareInfo{}
	for rows.Next() {
		var s ShareInfo
		if err := rows.Scan(&s.SpaceID, &s.Owner.ID, &s.Owner.Name, &s.Owner.Email); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		s := &out[i]
		if s.Folders, err = queryFolders(c, `SELECT r.id, `+folderName+` FROM shared_folders f JOIN records r ON r.app = ?2 AND r.space_id = f.space_id AND r.id = f.source_id AND r.deleted = 0
         WHERE f.space_id = ?1 ORDER BY 2 COLLATE NOCASE, r.id`, s.SpaceID, sharesApp); err != nil {
			return nil, err
		}
		if s.Members, err = queryPeople(c, `SELECT u.id, u.name, u.email FROM members m JOIN users u ON u.id = m.user_id
         WHERE m.space_id = ?1 AND m.role <> 'owner' ORDER BY u.name COLLATE NOCASE, u.email`, s.SpaceID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// sharesShare shares one of owner's media folders, making their shared space the first
// time. Sharing a folder that's already shared changes nothing. Returns the shared space.
func sharesShare(c *Conn, owner ID, ownerName string, folder ID) (ID, error) {
	if folder == sharesAudio {
		return "", refusedAudio
	}
	var space ID
	err := c.Tx(true, func() error {
		personal, err := sharesPersonalSpace(c, owner)
		if err != nil {
			return err
		}
		var source *Record
		if personal != nil {
			if source, err = recordsRecord(c, sharesApp, *personal, folder); err != nil {
				return err
			}
		}
		if source == nil || source.Deleted || source.Kind != sharesKind {
			return refusedNoFolder
		}
		err = c.QueryRow("SELECT space_id FROM share_spaces WHERE owner_id = ?1", owner).Scan(&space)
		found, err := noRows(err)
		if err != nil {
			return err
		}
		if !found {
			if space, err = spacesInsertShared(c, owner, sharesSpaceName(ownerName)); err != nil {
				return err
			}
			if _, err := c.Exec("INSERT INTO share_spaces(owner_id, space_id) VALUES(?1, ?2)", owner, space); err != nil {
				return err
			}
		}
		if _, err := c.Exec("INSERT OR IGNORE INTO shared_folders(space_id, source_id) VALUES(?1, ?2)", space, folder); err != nil {
			return err
		}
		return sharesCopy(c, sharesApp, space, source)
	})
	return space, err
}

// sharesUnshare stops sharing a folder: its copy becomes a deleted record, so members' apps
// drop it. The copy's change is written as the Rust server writes it (by the admin, from the
// computer "SuiteSpot"); the Sync Activity page reads the unshare from its own event
// (storedUnshare), with the folder's name as it was.
func sharesUnshare(c *Conn, space, folder ID, by *User) error {
	return c.Tx(true, func() error {
		n, err := c.Changed("DELETE FROM shared_folders WHERE space_id = ?1 AND source_id = ?2", space, folder)
		if err != nil {
			return err
		}
		if n == 0 {
			is, err := sharesIsShareSpace(c, space)
			if err != nil {
				return err
			}
			if is {
				return refusedNotShared
			}
			return refusedNoShare
		}
		names, err := queryAll(c, scanString, "SELECT "+folderName+" FROM records r WHERE r.app = ?1 AND r.space_id = ?2 AND r.id = ?3 AND r.deleted = 0",
			sharesApp, space, folder)
		if err != nil {
			return err
		}
		if err := sharesRemoveCopy(c, sharesApp, space, folder, by.Name, "SuiteSpot"); err != nil || len(names) == 0 {
			return err
		}
		var at int64
		if err := c.QueryRow("SELECT modified_at FROM records WHERE app = ?1 AND space_id = ?2 AND id = ?3", sharesApp, space, folder).Scan(&at); err != nil {
			return err
		}
		return activityRecord(c, at, storedUnshare, by.ID, activityDetail{By: by.Name, Space: space, Folders: names})
	})
}

// sharesAddMember lets someone see the share's folders. Adding a member twice changes
// nothing.
func sharesAddMember(c *Conn, space, user ID) error {
	owner, err := sharesOwner(c, space)
	switch {
	case err != nil:
		return err
	case owner == nil:
		return refusedNoShare
	case *owner == user:
		return refusedOwner
	}
	return spacesSetMember(c, space, user, RoleViewer)
}

func sharesRemoveMember(c *Conn, space, user ID) error {
	owner, err := sharesOwner(c, space)
	switch {
	case err != nil:
		return err
	case owner == nil:
		return refusedNoShare
	case *owner == user:
		return refusedOwner
	}
	n, err := c.Changed("DELETE FROM members WHERE space_id = ?1 AND user_id = ?2", space, user)
	if err != nil {
		return err
	}
	if n == 0 {
		return refusedNotMember
	}
	return nil
}
