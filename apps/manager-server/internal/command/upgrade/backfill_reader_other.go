//go:build !unix

package upgrade

func canDirectOpenTargetWAL(string) bool {
	return false
}
