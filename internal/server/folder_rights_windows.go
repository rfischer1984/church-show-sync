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

	"suitesync/internal/installation"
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

// CheckDataFolder is an error when ordinary users of this computer can open the data folder.
// Something directly in it that they can open is closed to them: a file that was moved here keeps
// its own list, and can be opened although the folder is closed.
//
// notes are for the log: what was closed, and single people who were let in. An administrator let
// them in, maybe with Continue when Explorer asked, so it isn't a reason to leave a church without
// its server.
func CheckDataFolder(data string) (notes []string, err error) {
	if err := checkInstalledFolder(data); err != nil {
		return nil, err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("can't tell which account the server has: %w", err)
	}
	service := me.User.Sid
	trusted := []string{sidSystem, sidAdministrators, service.String()}
	// It stays open until the server ends, so nobody can put another folder in its place after this.
	h, what, err := openItself(data, readRights)
	if err != nil {
		return nil, fmt.Errorf("can't open the server's data folder: %w", err)
	}
	if what != aFolder {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("the server didn't start, because %s is a link to another place, and somebody else could have made it: %w. The server's data must be in a real folder there. Remove the link, and run the installer again", data, ErrNotOurFolder)
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("can't read who may open %s: %w", data, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, fmt.Errorf("can't read who owns %s: %w", data, err)
	}
	if !slices.Contains(trusted, owner.String()) {
		return nil, notOurs(data, accountName(owner))
	}
	groups, people, err := letIn(sd, trusted)
	if err != nil {
		return nil, fmt.Errorf("can't read who may open %s: %w", data, err)
	}
	if len(groups) > 0 {
		return nil, fmt.Errorf("other people who use this computer could read the accounts, the server's key and everyone's files, so the server didn't start: %s can open %s. Run the installer again and choose Repair",
			names(groups), data)
	}
	if len(people) > 0 {
		notes = append(notes, names(people)+" can open "+data+". Everything the server keeps is in there")
	}
	entries, err := os.ReadDir(data)
	if err != nil {
		return nil, fmt.Errorf("can't open the server's data folder: %w", err)
	}
	for _, e := range entries {
		path := filepath.Join(data, e.Name())
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if errors.Is(err, fs.ErrNotExist) {
			continue // gone since
		}
		if err != nil {
			return nil, fmt.Errorf("can't read who may open %s: %w", path, err)
		}
		groups, people, err := letIn(sd, trusted)
		if err != nil {
			return nil, fmt.Errorf("can't read who may open %s: %w", path, err)
		}
		if len(groups) > 0 {
			link := e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0
			switch {
			case !isServers(e.Name()):
				notes = append(notes, names(groups)+" can open "+path+". It isn't one of the server's files, so the server left it as it is")
			case link:
				return nil, fmt.Errorf("other people who use this computer could read what the server keeps, so it didn't start: %s can open the place that %s leads to. Give that folder the same rights as %s, in its Properties under Security, and start the server again",
					names(groups), path, data)
			case closeAgain(path, service) == nil:
				notes = append(notes, names(groups)+" could open "+path+", so the server closed it to them")
			default:
				return nil, fmt.Errorf("other people who use this computer could read what the server keeps, so it didn't start: %s can open %s. Run the installer again and choose Repair",
					names(groups), path)
			}
		} else if len(people) > 0 {
			notes = append(notes, names(people)+" can open "+path)
		}
	}
	return notes, nil
}

// notOurs: anybody can make a folder in ProgramData before the installer does, with a database and
// an admin of their own in it.
func notOurs(data, owner string) error {
	return fmt.Errorf("the server didn't start, because the data folder %s belongs to %s, so somebody else could read and change everything in it: %w. If you don't know where it's from, rename it and run the installer again. If you put it there yourself, open a terminal with Run as administrator, run this, and then run the installer again: %s",
		data, owner, ErrNotOurFolder, fmt.Sprintf(`icacls "%s" /setowner *%s`, data, sidAdministrators))
}

// isServers: the server keeps something under this name in its data folder. Anything else there was
// put there by an administrator, and must not keep the server from starting.
func isServers(name string) bool {
	for _, own := range []string{"sync.sqlite", "blobs", "backups", "safety-copies", "restore", "before-restore",
		installation.LogFolder, envFile, identityFile, mailPasswordFile, installation.SetupCodeFile} {
		if strings.HasPrefix(strings.ToLower(name), own) {
			return true
		}
	}
	return false
}

func names(accounts []*windows.SID) string {
	var all []string
	for _, sid := range accounts {
		all = append(all, accountName(sid))
	}
	return strings.Join(all, ", ")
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
