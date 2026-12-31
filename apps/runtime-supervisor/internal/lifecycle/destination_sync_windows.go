//go:build windows

package lifecycle

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func syncDestinationDirectory(name string) error {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("refusing reparse point %s", name)
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("expected directory at %s", name)
	}
	return nil
}
