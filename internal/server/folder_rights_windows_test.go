package server

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestWhoADataFolderLetsIn(t *testing.T) {
	const (
		service = "S-1-5-80-1-2-3-4-5"
		person  = "S-1-5-21-1-2-3-1001"
		closed  = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + service + ")"
	)
	for _, c := range []struct {
		what, list     string
		groups, people []string
	}{
		{"as the installer makes it", closed, nil, nil},
		{"whoever makes a file has it", closed + "(A;OICIIO;GA;;;CO)", nil, nil},
		{"a new folder in ProgramData", "D:(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIIOID;GA;;;CO)(A;OICIID;0x1200a9;;;BU)(A;CIID;DCLCRPCR;;;BU)", []string{"S-1-5-32-545"}, nil},
		{"only files made later", closed + "(A;OICIIO;GR;;;BU)", []string{"S-1-5-32-545"}, nil},
		{"everyone who signed in may add files", closed + "(A;;0x2;;;AU)", []string{"S-1-5-11"}, nil},
		{"everyone, though somebody is refused", "D:P(D;;FA;;;" + person + ")(A;;GR;;;WD)", []string{"S-1-1-0"}, nil},
		{"seeing that it's there", closed + "(A;;0x100080;;;BU)", nil, nil},
		{"a person", closed + "(A;OICI;FA;;;" + person + ")", nil, []string{person}},
		{"a domain's users", closed + "(A;OICI;GR;;;S-1-5-21-1-2-3-513)", []string{"S-1-5-21-1-2-3-513"}, nil},
		{"every service", closed + "(A;OICI;GR;;;S-1-5-80-0)", []string{"S-1-5-80-0"}, nil},
		{"apps from the store", closed + "(A;OICI;GR;;;S-1-15-2-1)", []string{"S-1-15-2-1"}, nil},
	} {
		sd, err := windows.SecurityDescriptorFromString(c.list)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		groups, people, err := letIn(sd, []string{sidSystem, sidAdministrators, service})
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		same := func(what string, got []*windows.SID, want []string) {
			ok := len(got) == len(want)
			for i := range got {
				ok = ok && got[i].String() == want[i]
			}
			if !ok {
				t.Errorf("%s: %s are %v, want %v", c.what, what, got, want)
			}
		}
		same("groups", groups, c.groups)
		same("people", people, c.people)
	}
}

func TestDataFolderWithoutAList(t *testing.T) {
	sd, err := windows.NewSecurityDescriptor()
	if err != nil {
		t.Fatal(err)
	}
	if err := sd.SetDACL(nil, true, false); err != nil {
		t.Fatal(err)
	}
	if groups, _, err := letIn(sd, nil); err != nil || len(groups) != 1 || groups[0].String() != "S-1-1-0" {
		t.Fatalf("Windows lets everybody in then: %v, %v", groups, err)
	}
}
