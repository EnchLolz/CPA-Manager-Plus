//go:build unix

package sqlite

import (
	"fmt"
	"os"
	"reflect"
)

func fileChangeStampFromInfo(info os.FileInfo) (string, bool) {
	if info == nil {
		return "", false
	}
	stat := reflect.ValueOf(info.Sys())
	if stat.Kind() == reflect.Pointer && !stat.IsNil() {
		stat = stat.Elem()
	}
	if stat.Kind() == reflect.Struct {
		for _, name := range []string{"Ctim", "Ctimespec"} {
			if stamp := stat.FieldByName(name); stamp.IsValid() && stamp.CanInterface() {
				value := fmt.Sprint(stamp.Interface())
				if value != "" {
					return value, true
				}
			}
		}
		if seconds, nanos := stat.FieldByName("Ctime"), stat.FieldByName("Ctimensec"); seconds.IsValid() && nanos.IsValid() && seconds.CanInterface() && nanos.CanInterface() {
			value := fmt.Sprint(seconds.Interface(), ":", nanos.Interface())
			if value != "" {
				return value, true
			}
		}
	}
	return "", false
}

func fileChangeStampForPath(_ string, info os.FileInfo) (string, bool) {
	return fileChangeStampFromInfo(info)
}

func fileChangeStampForFile(_ *os.File, info os.FileInfo) (string, bool) {
	return fileChangeStampFromInfo(info)
}
