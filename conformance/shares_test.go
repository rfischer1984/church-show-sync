package conformance

// Shared media folders over HTTP. Accounts come from the binary's own `user add`.

import "testing"

func shFolder(op, id, space string, base int64, name, hash string) M {
	return M{"op_id": op, "id": id, "space": space, "kind": "mediafolder", "base_rev": base, "name": name,
		"body": M{"name": name, "items": []any{hash}, "files": M{hash: "picture.jpg"}}, "refs": []any{hash}}
}

func shLogin(s *T, email, app string) string {
	s.t.Helper()
	return s.login(email, app, "Mac")
}

func shSpaces(s *T, token string) []any {
	s.t.Helper()
	r := s.call("GET", "/v1/spaces", token, nil)
	if r.Code != 200 {
		s.t.Fatalf("spaces: %d %s", r.Code, r.Bytes)
	}
	return arr(get(r.V, "spaces"))
}

func shUpload(s *T, token string, b []byte) string {
	s.t.Helper()
	c, h := s.upload(token, b)
	if c != 201 {
		s.t.Fatalf("upload: %d", c)
	}
	return h
}

func shBlob(s *T, token, hash string) int {
	s.t.Helper()
	return s.call("GET", "/v1/blobs/"+hash, token, nil).Code
}

func shChanges(s *T, token, space string, since int64) Res {
	s.t.Helper()
	return s.changes(token, space, since)
}

func TestASharedFolderFollowsItsOriginal(t *testing.T) {
	s := newT(t)
	s.account("admin@x.org", "Admin", true)
	owner := s.account("pat@x.org", "Pat Lee", false)
	viewer := s.account("sam@x.org", "Sam", false)
	admin := shLogin(s, "admin@x.org", "suite-admin")
	pat := shLogin(s, "pat@x.org", "churchshow")
	sam := shLogin(s, "sam@x.org", "churchshow")
	home := s.personal(pat)

	first := shUpload(s, pat, []byte("first picture"))
	second := shUpload(s, pat, []byte("second picture"))
	eq(t, get(s.push(pat, shFolder("o1", "easter", home, 0, "Easter", first)), "status"), "ok")
	eq(t, get(s.push(pat, shFolder("o2", "audio", home, 0, "Audio", first)), "status"), "ok")

	// The folder list leaves out the audio list, which can't be shared.
	r := s.call("GET", "/v1/admin/accounts/"+owner+"/folders", admin, nil)
	eq(t, r.Code, 200)
	eq(t, r.V, []any{M{"id": "easter", "name": "Easter"}})
	r = s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "audio"})
	eq(t, r.Code, 400)
	eq(t, get(r.V, "error"), "The audio list can't be shared. Pick a media folder.")
	r = s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "nope"})
	eq(t, r.Code, 404)

	// Sharing twice gives the same space and doesn't change the copy.
	r = s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "easter"})
	eq(t, r.Code, 200, string(r.Bytes))
	space := get(r.V, "space_id").(string)
	again := s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "easter"})
	eq(t, get(again.V, "space_id"), space)

	r = s.call("PUT", "/v1/admin/shares/"+space+"/members/"+owner, admin, nil)
	eq(t, r.Code, 400)
	for range 2 {
		r = s.call("PUT", "/v1/admin/shares/"+space+"/members/"+viewer, admin, nil)
		eq(t, r.Code, 204, string(r.Bytes))
	}

	// The viewer sees the space, grouped under the owner's name.
	spaces := shSpaces(s, sam)
	eq(t, get(spaces[0], "owner"), M{"id": viewer, "name": "Sam"})
	eq(t, spaces[1], M{"id": space, "name": "Shared by Pat Lee", "kind": "shared", "role": "viewer", "owner": M{"id": owner, "name": "Pat Lee"}})

	ch := shChanges(s, sam, space, 0)
	eq(t, ch.Code, 200)
	list := arr(get(ch.V, "changes"))
	eq(t, len(list), 1, string(ch.Bytes))
	eq(t, get(list[0], "id"), "easter")
	eq(t, get(list[0], "kind"), "mediafolder")
	eq(t, get(list[0], "rev"), 1)
	eq(t, get(list[0], "body", "files", first), "picture.jpg")
	eq(t, get(list[0], "refs"), []any{first})
	eq(t, shBlob(s, sam, first), 200)
	eq(t, shBlob(s, sam, second), 404)
	upto := num(get(ch.V, "upto"))

	// Nobody changes the copy directly, not even the owner.
	eq(t, get(s.push(sam, shFolder("v1", "easter", space, 1, "Mine", first)), "status"), "denied")
	eq(t, get(s.push(pat, shFolder("o3", "easter", space, 1, "Mine", first)), "status"), "denied")

	// The owner edits the original: the copy follows.
	eq(t, get(s.push(pat, shFolder("o4", "easter", home, 1, "Easter Sunday", second)), "status"), "ok")
	ch = shChanges(s, sam, space, upto)
	list = arr(get(ch.V, "changes"))
	eq(t, len(list), 1, string(ch.Bytes))
	eq(t, get(list[0], "rev"), 2)
	eq(t, get(list[0], "name"), "Easter Sunday")
	eq(t, get(list[0], "refs"), []any{second})
	eq(t, shBlob(s, sam, second), 200)
	eq(t, shBlob(s, sam, first), 404)
	upto = num(get(ch.V, "upto"))

	r = s.call("GET", "/v1/admin/shares", admin, nil)
	eq(t, r.Code, 200)
	eq(t, r.V, []any{M{"space_id": space, "owner": M{"id": owner, "name": "Pat Lee", "email": "pat@x.org"},
		"folders": []any{M{"id": "easter", "name": "Easter Sunday"}},
		"members": []any{M{"id": viewer, "name": "Sam", "email": "sam@x.org"}}}})

	// Unsharing deletes the copy and ends file access, except for files the viewer has themselves.
	own := shUpload(s, sam, []byte("first picture"))
	eq(t, own, first)
	r = s.call("DELETE", "/v1/admin/shares/"+space+"/folders/easter", admin, nil)
	eq(t, r.Code, 204)
	r = s.call("DELETE", "/v1/admin/shares/"+space+"/folders/easter", admin, nil)
	eq(t, r.Code, 404)
	ch = shChanges(s, sam, space, upto)
	eq(t, get(ch.V, "changes", 0, "id"), "easter")
	eq(t, get(ch.V, "changes", 0, "deleted"), true)
	eq(t, get(ch.V, "changes", 0, "rev"), 3)
	eq(t, shBlob(s, sam, second), 404)
	eq(t, shBlob(s, sam, first), 200)
	// Later edits to the original no longer reach the space.
	upto = num(get(ch.V, "upto"))
	eq(t, get(s.push(pat, shFolder("o5", "easter", home, 2, "Easter again", second)), "status"), "ok")
	eq(t, get(shChanges(s, sam, space, upto).V, "changes"), []any{})

	// Shared again, then the owner deletes the original: the copy and the share go.
	s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "easter"})
	ch = shChanges(s, sam, space, upto)
	eq(t, get(ch.V, "changes", 0, "deleted"), false)
	eq(t, get(ch.V, "changes", 0, "rev"), 4)
	upto = num(get(ch.V, "upto"))
	gone := M{"op_id": "o6", "id": "easter", "space": home, "kind": "mediafolder", "base_rev": 3, "deleted": true}
	eq(t, get(s.push(pat, gone), "status"), "ok")
	ch = shChanges(s, sam, space, upto)
	eq(t, get(ch.V, "changes", 0, "deleted"), true)
	r = s.call("GET", "/v1/admin/shares", admin, nil)
	eq(t, get(r.V, 0, "folders"), []any{})

	// A removed member loses the space.
	r = s.call("DELETE", "/v1/admin/shares/"+space+"/members/"+viewer, admin, nil)
	eq(t, r.Code, 204)
	r = s.call("DELETE", "/v1/admin/shares/"+space+"/members/"+viewer, admin, nil)
	eq(t, r.Code, 404)
	eq(t, shChanges(s, sam, space, 0).Code, 403)
	eq(t, len(shSpaces(s, sam)), 1)
}

func TestRenamingTheOwnerRenamesTheSpace(t *testing.T) {
	s := newT(t)
	s.account("admin@x.org", "Admin", true)
	owner := s.account("pat@x.org", "Pat", false)
	admin := shLogin(s, "admin@x.org", "suite-admin")
	pat := shLogin(s, "pat@x.org", "churchshow")
	home := s.personal(pat)
	h := shUpload(s, pat, []byte("picture"))
	s.push(pat, shFolder("o1", "f", home, 0, "Songs", h))
	s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "f"})
	r := s.json("PATCH", "/v1/admin/accounts/"+owner, admin, M{"name": "Pat Lee"})
	eq(t, r.Code, 200)
	spaces := shSpaces(s, pat)
	eq(t, get(spaces[1], "name"), "Shared by Pat Lee")
	eq(t, get(spaces[1], "owner", "name"), "Pat Lee")
	eq(t, get(spaces[1], "role"), "owner")
}

func TestOnlyAdminsManageSharing(t *testing.T) {
	s := newT(t)
	s.account("admin@x.org", "Admin", true)
	owner := s.account("pat@x.org", "Pat", false)
	other := s.account("sam@x.org", "Sam", false)
	admin := shLogin(s, "admin@x.org", "suite-admin")
	pat := shLogin(s, "pat@x.org", "churchshow")
	home := s.personal(pat)
	h := shUpload(s, pat, []byte("picture"))
	s.push(pat, shFolder("o1", "f", home, 0, "Songs", h))
	v := s.json("POST", "/v1/admin/shares", admin, M{"owner_id": owner, "folder_id": "f"}).V
	space := get(v, "space_id").(string)

	calls := []struct {
		method, uri string
		body        any
	}{
		{"GET", "/v1/admin/shares", nil},
		{"GET", "/v1/admin/accounts/" + owner + "/folders", nil},
		{"POST", "/v1/admin/shares", M{"owner_id": owner, "folder_id": "f"}},
		{"DELETE", "/v1/admin/shares/" + space + "/folders/f", nil},
		{"PUT", "/v1/admin/shares/" + space + "/members/" + other, nil},
		{"DELETE", "/v1/admin/shares/" + space + "/members/" + other, nil},
	}
	for _, c := range calls {
		var r Res
		if c.body == nil {
			r = s.call(c.method, c.uri, pat, nil)
		} else {
			r = s.json(c.method, c.uri, pat, c.body)
		}
		eq(t, r.Code, 403, c.method, " ", c.uri)
		eq(t, get(r.V, "error"), "Only the server's admin can do that.")
	}

	// Unknown ids get plain answers.
	r := s.call("GET", "/v1/admin/accounts/nobody/folders", admin, nil)
	eq(t, []any{r.Code, get(r.V, "error")}, []any{404, "There's no such account."})
	r = s.call("PUT", "/v1/admin/shares/"+space+"/members/nobody", admin, nil)
	eq(t, r.Code, 404)
	r = s.call("PUT", "/v1/admin/shares/nope/members/"+other, admin, nil)
	eq(t, []any{r.Code, get(r.V, "error")}, []any{404, "There's no such share. Refresh the page."})
	r = s.call("DELETE", "/v1/admin/shares/nope/folders/f", admin, nil)
	eq(t, r.Code, 404)
}
