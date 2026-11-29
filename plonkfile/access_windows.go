//go:build windows

package plonkfile

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func readFlags() int                             { return os.O_RDONLY }
func openReadOnly(path string) (*os.File, error) { return os.Open(path) }

func checkAccess(f *os.File, _ os.FileInfo, credential bool) ([]string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("cannot determine current file owner")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect file ownership and ACL")
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, fmt.Errorf("cannot inspect file owner")
	}
	ownerOK := windows.EqualSid(owner, user.User.Sid)
	if credential && owner.IsWellKnown(windows.WinLocalSystemSid) {
		ownerOK = true
	}
	if !ownerOK && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		groups, err := token.GetTokenGroups()
		if err != nil {
			return nil, fmt.Errorf("cannot determine current file owner groups")
		}
		ownerOK = hasEnabledAdministrators(groups.AllGroups())
	}
	if !ownerOK {
		return nil, fmt.Errorf("file must be owned by the user running plonk; choose a profiles directory you own")
	}
	warning := []string{fmt.Sprintf("warning: file %q grants access beyond its owner, SYSTEM and Administrators; use icacls to restrict access", f.Name())}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return warning, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			return warning, nil
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		// Object/callback allow ACEs require richer interpretation. Warn rather
		// than claiming these ACLs are restricted.
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return warning, nil
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Mask != 0 && !windows.EqualSid(sid, user.User.Sid) &&
			!sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return warning, nil
		}
	}
	return nil, nil
}

// Elevated Windows processes can create Administrators-owned files. A filtered
// UAC token carries this group as deny-only, which must not authorize ownership.
func hasEnabledAdministrators(groups []windows.SIDAndAttributes) bool {
	for _, group := range groups {
		if group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return group.Attributes&windows.SE_GROUP_ENABLED != 0 &&
				group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0
		}
	}
	return false
}
