//go:build windows

package cpaexport

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func exportedFileSecurityLabel() string {
	return "owner-only DACL"
}

func currentUserSIDString() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("resolve current Windows user SID: %w", err)
	}
	if user == nil || user.User.Sid == nil {
		return "", errors.New("current Windows process token has no user SID")
	}
	return user.User.Sid.String(), nil
}

func ownerOnlySecurityAttributes(forDir bool) (*windows.SecurityAttributes, error) {
	sidStr, err := currentUserSIDString()
	if err != nil {
		return nil, err
	}
	// D:P blocks ACL inheritance from the parent directory so a broadly readable
	// parent cannot grant access to the exported plaintext key.
	sddl := fmt.Sprintf("D:P(A;;FA;;;%s)", sidStr)
	if forDir {
		sddl = fmt.Sprintf("D:P(A;OICI;FA;;;%s)", sidStr)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("build owner-only Windows security descriptor: %w", err)
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func createPrivateDir(path string) error {
	sa, err := ownerOnlySecurityAttributes(true)
	if err != nil {
		return err
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(pathPtr, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return &os.PathError{Op: "mkdir", Path: path, Err: os.ErrExist}
		}
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

func openNewPrivateFile(path string) (*os.File, error) {
	sa, err := ownerOnlySecurityAttributes(false)
	if err != nil {
		return nil, err
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_WRITE|windows.READ_CONTROL|windows.WRITE_DAC,
		0,
		sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrExist}
		}
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func enforcePrivateFileMode(file *os.File) error {
	sidStr, err := currentUserSIDString()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(
		windows.Handle(file.Fd()),
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("read Windows file security descriptor: %w", err)
	}
	return verifyProtectedOwnerOnlyDACL(sd, sidStr)
}

func verifyProtectedOwnerOnlyDACL(sd *windows.SECURITY_DESCRIPTOR, expectedSID string) error {
	if sd == nil {
		return errors.New("Windows security descriptor is nil")
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("read Windows security descriptor control flags: %w", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("exported file DACL is not protected against parent inheritance")
	}
	wantSD, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)", expectedSID))
	if err != nil {
		return fmt.Errorf("canonicalize expected Windows DACL: %w", err)
	}
	wantSDDL := wantSD.String()
	wantAISDDL := strings.Replace(wantSDDL, "D:P(", "D:PAI(", 1)
	gotSDDL := sd.String()
	if gotSDDL != wantSDDL && gotSDDL != wantAISDDL {
		return fmt.Errorf("exported file DACL %q does not match strict owner-only policy", gotSDDL)
	}
	return nil
}

func hasMultipleLinksTarget(path string, _ os.FileInfo) (bool, error) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	handle, err := windows.CreateFile(
		pathPtr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return false, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return false, err
	}
	return info.NumberOfLinks > 1, nil
}

func publishPrivateFileNoOverwrite(tmpPath string, targetPath string, _ []byte) error {
	src, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return err
	}
	// MoveFileEx without MOVEFILE_REPLACE_EXISTING atomically fails if targetPath exists.
	if err := windows.MoveFileEx(src, dst, 0); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return fmt.Errorf("output file %s already exists; refusing to overwrite", targetPath)
		}
		return fmt.Errorf("publish export file %s: %w", targetPath, err)
	}
	return nil
}

func verifyPublishedPrivateFile(targetPath string) error {
	info, err := os.Lstat(targetPath)
	if err != nil {
		return fmt.Errorf("verify exported file %s: %w", targetPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("exported file %s is not a regular file", targetPath)
	}
	if multiple, linkErr := hasMultipleLinksTarget(targetPath, info); linkErr == nil && multiple {
		return fmt.Errorf("exported file %s unexpectedly has multiple hard links", targetPath)
	}
	sidStr, err := currentUserSIDString()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(
		targetPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("verify Windows DACL on %s: %w", targetPath, err)
	}
	return verifyProtectedOwnerOnlyDACL(sd, sidStr)
}

func syncParentDirBestEffort(string) {}
