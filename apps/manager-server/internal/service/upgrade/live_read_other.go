//go:build !unix

package upgrade

import "os"

type liveReadIdentity struct{}

func liveReadEligiblePlatform(_ string, _, _, _ os.FileInfo, _ bool) (liveReadIdentity, bool) {
	return liveReadIdentity{}, false
}

func liveReadIdentityMatches(_ string, _ liveReadIdentity) bool {
	return false
}
