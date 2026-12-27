package server

// Comments on a team service and each person's read position
//.

import (
	"strings"
	"unicode/utf8"
)

type Comment struct {
	ID         ID     `json:"id"`
	ParentID   *ID    `json:"parent_id"`
	SectionID  *ID    `json:"section_id"`
	ItemID     *ID    `json:"item_id"`
	AuthorID   ID     `json:"author_id"`
	AuthorName string `json:"author_name"`
	Text       string `json:"text"`
	CreatedAt  int64  `json:"created_at"`
	Cursor     int64  `json:"cursor"`
}

const commentFields = "id, parent_id, section_id, item_id, author_id, author_name, text, created_at, seq"

func scanComment(r scanner) (*Comment, error) {
	var m Comment
	if err := r.Scan(&m.ID, &m.ParentID, &m.SectionID, &m.ItemID, &m.AuthorID, &m.AuthorName, &m.Text, &m.CreatedAt, &m.Cursor); err != nil {
		return nil, err
	}
	return &m, nil
}

type Comments struct {
	Comments []*Comment `json:"comments"`
	Unread   int64      `json:"unread"`
}

func teamServicesComments(c *Conn, team, id ID, s *Session) (*Comments, error) {
	a, err := loadAccess(c, team, id, s, false)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query("SELECT "+commentFields+" FROM team_service_comments WHERE service_id = ?1 ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	out := &Comments{Comments: []*Comment{}}
	for rows.Next() {
		m, err := scanComment(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out.Comments = append(out.Comments, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	err = c.QueryRow(`SELECT COUNT(*) FROM team_service_comments
         WHERE service_id = ?1 AND author_id <> ?2
           AND seq > COALESCE((SELECT through FROM team_service_reads WHERE service_id = ?1 AND user_id = ?2), 0)`, id, a.user.ID).Scan(&out.Unread)
	return out, err
}

type CommentDraft struct {
	ID        ID     `json:"id"`
	ParentID  *ID    `json:"parent_id"`
	SectionID *ID    `json:"section_id"`
	ItemID    *ID    `json:"item_id"`
	Text      string `json:"text"`
}

func findComment(c *Conn, service, comment ID) (*Comment, error) {
	m, err := scanComment(c.QueryRow("SELECT "+commentFields+" FROM team_service_comments WHERE service_id = ?1 AND id = ?2", service, comment))
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return m, nil
}

func sameID(a, b *ID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func teamServicesPostComment(c *Conn, team, service ID, s *Session, draft CommentDraft) (*Comment, error) {
	var out *Comment
	err := c.Tx(true, func() error {
		a, err := loadAccess(c, team, service, s, false)
		if err != nil {
			return err
		}
		if err := a.require(PermissionComment); err != nil {
			return err
		}
		text := strings.TrimSpace(draft.Text)
		if text == "" || utf8.RuneCountInString(text) > 4000 {
			return invalid("Write a comment between 1 and 4,000 characters.")
		}
		sectionID, itemID := draft.SectionID, draft.ItemID
		if draft.ParentID != nil {
			parent, err := findComment(c, service, *draft.ParentID)
			if err != nil {
				return err
			}
			if parent == nil {
				return invalid("That comment thread couldn't be found.")
			}
			if (draft.SectionID != nil && !sameID(draft.SectionID, parent.SectionID)) ||
				(draft.ItemID != nil && !sameID(draft.ItemID, parent.ItemID)) {
				return invalid("A reply belongs to the same section or item as its thread.")
			}
			sectionID, itemID = parent.SectionID, parent.ItemID
		}
		existing, err := findComment(c, service, draft.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.AuthorID == a.user.ID && sameID(existing.ParentID, draft.ParentID) &&
				sameID(existing.SectionID, sectionID) && sameID(existing.ItemID, itemID) && existing.Text == text {
				out = existing
				return errRollback
			}
			return conflict("That comment ID is already in use.")
		}
		if draft.ParentID == nil && (sectionID != nil || itemID != nil) {
			v, err := loadVersion(c, service, a.head.revision)
			if err != nil {
				return err
			}
			if v == nil {
				return errNotFound
			}
			if !v.Body.hasAnchor(sectionID, itemID) {
				return invalid("That section or item couldn't be found.")
			}
		}
		out, err = scanComment(c.QueryRow(`INSERT INTO team_service_comments(service_id, id, parent_id, section_id, item_id, author_id, author_name, text, created_at)
                  VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9) RETURNING `+commentFields,
			service, draft.ID, nullable(draft.ParentID), nullable(sectionID), nullable(itemID), a.user.ID, a.user.Name, text, now()))
		return err
	})
	return out, err
}

// teamServicesReadComments moves the user's read position up to a comment, given by its id
// or its cursor. Reports whether that moved it: it never moves back.
func teamServicesReadComments(c *Conn, team, service ID, s *Session, byID *ID, cursor int64) (moved bool, err error) {
	err = c.Tx(true, func() error {
		a, err := loadAccess(c, team, service, s, false)
		if err != nil {
			return err
		}
		var position int64
		if byID != nil {
			err = c.QueryRow("SELECT seq FROM team_service_comments WHERE service_id = ?1 AND id = ?2", service, *byID).Scan(&position)
		} else {
			err = c.QueryRow("SELECT seq FROM team_service_comments WHERE service_id = ?1 AND seq = ?2", service, cursor).Scan(&position)
		}
		if ok, err := noRows(err); !ok {
			if err != nil {
				return err
			}
			return invalid("That comment couldn't be found.")
		}
		n, err := c.Changed(`INSERT INTO team_service_reads(service_id, user_id, through) VALUES(?1, ?2, ?3)
         ON CONFLICT(service_id, user_id) DO UPDATE SET through = excluded.through WHERE excluded.through > through`, service, a.user.ID, position)
		moved = n > 0
		return err
	})
	return moved, err
}
