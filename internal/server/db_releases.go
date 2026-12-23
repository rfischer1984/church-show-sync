package server

// App releases, for update checks.

import "sort"

const releaseCols = "app, platform, version, notes, file, size, file_name, signature, published"

func scanRelease(r scanner) (Release, error) {
	var x Release
	var size int64
	err := r.Scan(&x.App, &x.Platform, &x.Version, &x.Notes, &x.Sha256, &size, &x.FileName, &x.Signature, &x.Published)
	x.Size = uint64(size)
	return x, err
}

func queryReleases(c *Conn, q string, args ...any) ([]Release, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Release{}
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// releasesAdd is false when that app, platform and version is already published.
func releasesAdd(c *Conn, r *Release) (bool, error) {
	n, err := c.Changed("INSERT OR IGNORE INTO releases("+releaseCols+") VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)",
		r.App, r.Platform, r.Version, r.Notes, r.Sha256, int64(r.Size), r.FileName, r.Signature, now())
	return n == 1, err
}

// releasesAddAll lists every release or none of them: false, with nothing listed, when any
// is already published.
func releasesAddAll(c *Conn, releases []Release) (bool, error) {
	ok := true
	err := c.Tx(false, func() error {
		for i := range releases {
			added, err := releasesAdd(c, &releases[i])
			if err != nil {
				return err
			}
			if !added {
				ok = false
				return errRollback
			}
		}
		return nil
	})
	return ok && err == nil, err
}

func releasesGet(c *Conn, app, platform Name, version Version) (*Release, error) {
	r, err := scanRelease(c.QueryRow("SELECT "+releaseCols+" FROM releases WHERE app = ?1 AND platform = ?2 AND version = ?3", app, platform, version))
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &r, nil
}

// releasesList is every release (of one app, or all), newest first within each app and
// platform.
func releasesList(c *Conn, app *Name) ([]Release, error) {
	v, err := queryReleases(c, "SELECT "+releaseCols+" FROM releases WHERE ?1 IS NULL OR app = ?1", nullable(app))
	if err != nil {
		return nil, err
	}
	sort.SliceStable(v, func(i, j int) bool {
		a, b := v[i], v[j]
		if a.App != b.App {
			return a.App < b.App
		}
		if a.Platform != b.Platform {
			return a.Platform < b.Platform
		}
		return Newer(string(b.Version), string(a.Version)) < 0
	})
	return v, nil
}

// releasesLatest is the newest release for one app and platform.
func releasesLatest(c *Conn, app, platform Name) (*Release, error) {
	all, err := queryReleases(c, "SELECT "+releaseCols+" FROM releases WHERE app = ?1 AND platform = ?2", app, platform)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	// Like Rust's max_by: the last of equal ones wins.
	best := all[0]
	for _, r := range all[1:] {
		if Newer(string(r.Version), string(best.Version)) >= 0 {
			best = r
		}
	}
	return &best, nil
}

func releasesRemove(c *Conn, app, platform Name, version Version) (bool, error) {
	n, err := c.Changed("DELETE FROM releases WHERE app = ?1 AND platform = ?2 AND version = ?3", app, platform, version)
	return n > 0, err
}
