package conformance

import "golang.org/x/sys/windows"

// An administrator may have two rights that go past who may open a folder, and Git's shell turns
// them on. The servers these tests start would have them too, but the real service never does.
func init() {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		panic(err)
	}
	defer token.Close()
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		var off windows.Tokenprivileges
		off.PrivilegeCount = 1
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &off.Privileges[0].Luid); err != nil {
			panic(err)
		}
		if err := windows.AdjustTokenPrivileges(token, false, &off, 0, nil, nil); err != nil {
			panic(err)
		}
	}
}
