package server

// Saved versions of a team service: loading, saving, merging a save made on an older version,
// the version list and restoring.

func loadVersion(c *Conn, service ID, revision int64) (*serviceVersion, error) {
	v := &serviceVersion{Revision: revision, Refs: hashSet{}}
	var body string
	err := c.QueryRow("SELECT updated_at, updated_by, body FROM team_service_versions WHERE service_id = ?1 AND revision = ?2", service, revision).Scan(&v.UpdatedAt, &v.UpdatedBy, &body)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	rows, err := c.Query("SELECT hash FROM team_service_refs WHERE service_id = ?1 AND revision = ?2", service, revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h BlobHash
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		v.Refs[h] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if v.Body, err = parsePortable([]byte(body)); err != nil {
		return nil, err
	}
	return v, nil
}

func writeVersion(c *Conn, id ID, revision int64, body Portable, refs hashSet, user string) error {
	if _, err := c.Exec("INSERT INTO team_service_versions(service_id, revision, body, updated_at, updated_by) VALUES(?1, ?2, ?3, ?4, ?5)", id, revision, body.JSON(), now(), user); err != nil {
		return err
	}
	for _, h := range refs.sorted() {
		if _, err := c.Exec("INSERT INTO team_service_refs(service_id, revision, hash) VALUES(?1, ?2, ?3)", id, revision, h); err != nil {
			return err
		}
	}
	return nil
}

func saveVersion(c *Conn, id ID, head int64, body Portable, refs hashSet, user string) error {
	revision := head + 1
	if err := writeVersion(c, id, revision, body, refs, user); err != nil {
		return err
	}
	if _, err := c.Exec("UPDATE team_services SET revision = ?2 WHERE id = ?1", id, revision); err != nil {
		return err
	}
	return teamServicesPruneVersions(c, &id)
}

const baseGone = "That base version is no longer available. Refresh the service before saving again."

// mergeVersions loads the versions a save made on revision base merges with: base and the
// head. Old versions are pruned first, so a base the history no longer keeps is refused.
func mergeVersions(c *Conn, service ID, head, base int64) (*serviceVersion, *serviceVersion, error) {
	if err := teamServicesPruneVersions(c, &service); err != nil {
		return nil, nil, err
	}
	b, err := loadVersion(c, service, base)
	if err != nil {
		return nil, nil, err
	}
	if b == nil {
		return nil, nil, conflict(baseGone)
	}
	current, err := loadVersion(c, service, head)
	if err != nil {
		return nil, nil, err
	}
	if current == nil {
		return nil, nil, errNotFound
	}
	return b, current, nil
}

// checkBaseKept prunes old versions as mergeVersions does and checks that base is still kept,
// for a merge worked out before the writing transaction.
func checkBaseKept(c *Conn, service ID, base int64) error {
	if err := teamServicesPruneVersions(c, &service); err != nil {
		return err
	}
	var kept bool
	if err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM team_service_versions WHERE service_id = ?1 AND revision = ?2)", service, base).Scan(&kept); err != nil {
		return err
	}
	if !kept {
		return conflict(baseGone)
	}
	return nil
}

// mergeSave merges a Church Show save made on version b into the head version current. It
// reads presentation files, not the database.
func mergeSave(store *Blobs, b, current *serviceVersion, save serviceSave) (Portable, hashSet, error) {
	body, err := mergePortable(b.Body, current.Body, save.Body)
	if err != nil {
		return Portable{}, nil, err
	}
	// When one save removes a reference but an item from the other still uses it, carry the
	// reference and its file name forward from the authorized snapshots.
	available := current.Refs.union(save.Refs)
	required, err := assetsRequired(store, body, available)
	if err != nil {
		return Portable{}, nil, err
	}
	refs := hashSet{}
	for h := range available {
		if required[h] || !b.Refs[h] || (current.Refs[h] && save.Refs[h]) {
			refs[h] = true
		}
	}
	for h := range required {
		if _, ok := body.Files[h]; ok {
			continue
		}
		if f, ok := save.Body.Files[h]; ok {
			body.Files[h] = f
		} else if f, ok := current.Body.Files[h]; ok {
			body.Files[h] = f
		}
	}
	if len(refs) > Refs {
		return Portable{}, nil, invalid("A service uses too many files.")
	}
	if err := assetsValidateBody(body); err != nil {
		return Portable{}, nil, err
	}
	return body, refs, assetsValidateRefs(body, refs, required)
}

type versionSummary struct {
	Revision  int64  `json:"revision"`
	UpdatedAt int64  `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
}

type Versions struct {
	Versions []versionSummary `json:"versions"`
}

func teamServicesVersions(c *Conn, team, id ID, s *Session) (*Versions, error) {
	out := &Versions{}
	err := c.Tx(true, func() error {
		if _, err := loadAccess(c, team, id, s, false); err != nil {
			return err
		}
		var err error
		out.Versions, err = serviceVersions(c, id)
		return err
	})
	return out, err
}

// serviceVersions trims the service's history as the nightly trim would, then lists what's
// left, newest first. Run it in a transaction.
func serviceVersions(c *Conn, id ID) ([]versionSummary, error) {
	if err := teamServicesPruneVersions(c, &id); err != nil {
		return nil, err
	}
	return queryAll(c, func(r scanner) (v versionSummary, err error) {
		err = r.Scan(&v.Revision, &v.UpdatedAt, &v.UpdatedBy)
		return
	}, "SELECT revision, updated_at, updated_by FROM team_service_versions WHERE service_id = ?1 ORDER BY revision DESC", id)
}

func teamServicesRestore(c *Conn, team, id ID, s *Session, revision int64, op ID) (*Service, error) {
	var out *Service
	err := c.Tx(true, func() error {
		a, err := loadAccess(c, team, id, s, false)
		if err != nil {
			return err
		}
		if err := a.require(PermissionEdit); err != nil {
			return err
		}
		done, err := replay(c, a.user.ID, op, payload("restore", team, id, revision))
		if err != nil {
			return err
		}
		if !done {
			if err := teamServicesPruneVersions(c, &id); err != nil {
				return err
			}
			old, err := loadVersion(c, id, revision)
			if err != nil {
				return err
			}
			if old == nil {
				return errNotFound
			}
			if err := old.Body.validate(); err != nil {
				return err
			}
			if err := saveVersion(c, id, a.head.revision, old.Body, old.Refs, a.user.Name); err != nil {
				return err
			}
			if err := audit(c, id, a.user, auditRestored(revision)); err != nil {
				return err
			}
		}
		out, err = teamServicesGet(c, team, id, s)
		return err
	})
	return out, err
}
