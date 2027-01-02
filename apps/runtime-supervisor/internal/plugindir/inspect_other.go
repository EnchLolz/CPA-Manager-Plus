//go:build !unix && !windows

package plugindir

// DestinationUsesGatewayPluginDir reports whether destination/config.yaml sets
// plugins.dir to <gatewayDir>/plugins on non-unix/non-windows targets.
func DestinationUsesGatewayPluginDir(destinationRoot, gatewayAuth string) (bool, error) {
	return false, nil
}
