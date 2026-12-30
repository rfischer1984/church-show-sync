package server

// Who can open the data folder. In Docker only the server can. On Windows every folder has a list of
// people, and a new one in ProgramData lets everybody who uses the computer read it.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// opens is the rights that matter: reading, changing, removing, and changing the list or the owner.
const opens = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | fileDeleteChild | windows.DELETE |
	windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_ALL | windows.MAXIMUM_ALLOWED

const fileDeleteChild = 0x40

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidCreatorOwner   = "S-1-3-0" // on a folder: whoever makes a file in it
	sidOwnerRights    = "S-1-3-4"
)

// CheckDataFolder is an error when ordinary users of this computer can open the data folder or
// something directly in it. A file that was moved here keeps its own list, and one that lets people
// in can be opened although the folder is closed to them.
//
// also names single people who were let in. An administrator did that, maybe with Continue when
// Explorer asked, so it isn't a reason to leave a church without its server.
func CheckDataFolder(data string) (also []string, err error) {
	if err := checkInstalledFolder(data); err != nil {
		return nil, err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("can't tell which account the server has: %w", err)
	}
	own := me.User.Sid.String()
	trusted := []string{sidSystem, sidAdministrators, own}
	account := accountName(me.User.Sid)
	entries, err := os.ReadDir(data)
	if err != nil {
		return nil, fmt.Errorf("can't open the server's data folder: %w", err)
	}
	paths := []string{data}
	for _, e := range entries {
		paths = append(paths, filepath.Join(data, e.Name()))
	}
	for i, path := range paths {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
		if errors.Is(err, fs.ErrNotExist) {
			continue // gone since
		}
		if err != nil {
			return nil, fmt.Errorf("can't read who may open %s: %w", path, err)
		}
		fix := fmt.Sprintf(`icacls "%s" /reset /T`, path)
		if i == 0 {
			fix = fmt.Sprintf(`icacls "%s" /inheritance:r /grant:r "*%s:(OI)(CI)F" "*%s:(OI)(CI)F" "%s:(OI)(CI)F"`, path, sidSystem, sidAdministrators, account)
			owner, _, err := sd.Owner()
			if err != nil {
				return nil, fmt.Errorf("can't read who owns %s: %w", path, err)
			}
			if !slices.Contains(trusted, owner.String()) {
				// An owner can always change the list. Anybody can make a folder in ProgramData before
				// the installer does.
				return nil, fmt.Errorf("the server didn't start, because the data folder %s belongs to %s, who could read and change everything in it. If you know that the folder is right, open a terminal with Run as administrator, run this, and then run the installer again: %s",
					path, accountName(owner), fmt.Sprintf(`icacls "%s" /setowner *%s`, path, sidAdministrators))
			}
		}
		groups, people, err := letIn(sd, trusted)
		if err != nil {
			return nil, fmt.Errorf("can't read who may open %s: %w", path, err)
		}
		if len(groups) > 0 {
			var names []string
			for _, sid := range groups {
				names = append(names, accountName(sid))
				if i == 0 {
					fix += " /remove:g *" + sid.String()
				}
			}
			return nil, tooOpen(path, strings.Join(names, ", "), fix)
		}
		for _, sid := range people {
			also = append(also, accountName(sid)+" can open "+path)
		}
	}
	return also, nil
}

func tooOpen(path, who, fix string) error {
	return fmt.Errorf("other people who use this computer could read the accounts, the server's key and everyone's files, so the server didn't start: %s can open %s. Run the installer again to repair that. Or open a terminal with Run as administrator, run this, and start the server again: %s", who, path, fix)
}

// letIn is who a list lets in beside the trusted ones: groups of people, and single accounts.
// It doesn't look at who is refused, because a list that needs that is easy to get wrong.
func letIn(sd *windows.SECURITY_DESCRIPTOR, trusted []string) (groups, people []*windows.SID, err error) {
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		return nil, nil, err
	}
	acl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && acl == nil {
		return []*windows.SID{everyone}, nil, nil // no list at all lets everybody in
	}
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, nil, err
		}
		const allowedIf = 9 // ACCESS_ALLOWED_CALLBACK_ACE_TYPE, which starts the same
		if t := ace.Header.AceType; t != windows.ACCESS_ALLOWED_ACE_TYPE && t != allowedIf || ace.Mask&opens == 0 {
			continue
		}
		sid, err := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Copy()
		if err != nil {
			return nil, nil, err
		}
		s := sid.String()
		if seen[s] || slices.Contains(trusted, s) || s == sidCreatorOwner || s == sidOwnerRights {
			continue
		}
		seen[s] = true
		if oneAccount(sid) {
			people = append(people, sid)
		} else {
			groups = append(groups, sid)
		}
	}
	return groups, people, nil
}

// oneAccount: sid is one person's or one service's. Groups that every computer has are known by
// their numbers. For others Windows is asked, and an account it doesn't know, such as one that was
// removed, lets nobody in now.
func oneAccount(sid *windows.SID) bool {
	s := sid.String()
	if strings.HasPrefix(s, "S-1-5-80-") {
		return s != "S-1-5-80-0" // every service
	}
	if !strings.HasPrefix(s, "S-1-5-21-") && !strings.HasPrefix(s, "S-1-12-1-") {
		return false
	}
	switch sid.SubAuthority(uint32(sid.SubAuthorityCount() - 1)) {
	case 501, 513, 514, 515: // Guest, and a domain's users, guests and computers
		return false
	}
	_, _, kind, err := sid.LookupAccount("")
	return err != nil || kind != windows.SidTypeGroup && kind != windows.SidTypeAlias && kind != windows.SidTypeWellKnownGroup
}

// accountName is an account as people know it, or its number.
func accountName(sid *windows.SID) string {
	name, domain, _, err := sid.LookupAccount("")
	if err != nil || name == "" {
		return sid.String()
	}
	if domain == "" {
		return name
	}
	return domain + `\` + name
}
