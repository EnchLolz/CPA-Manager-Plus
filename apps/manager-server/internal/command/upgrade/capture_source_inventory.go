package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

type captureSourceInventoryOutput struct {
	Result    *upgradeservice.CaptureSourceInventoryResult `json:"result,omitempty"`
	Error     string                                       `json:"error,omitempty"`
	ErrorCode string                                       `json:"errorCode,omitempty"`
}

func runCaptureSourceInventory(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("upgrade capture-source-inventory", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sourceURL := flags.String("source-url", "", "live 1.x CPA base URL")
	keyFile := flags.String("source-management-key-file", "", "file containing the 1.x CPA management secret (falls back to CPA_MANAGEMENT_KEY)")
	outPath := flags.String("out", "", "required JSON capture path outside the future v2 data directory")
	target := flags.String("target", "", "optional v2 data directory for mirroring into an existing, unlocked database")
	asJSON := flags.Bool("json", false, "print the capture summary as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*sourceURL) == "" {
		return fmt.Errorf("%w: --source-url <url> is required and no positional arguments are accepted", ErrUsage)
	}
	if strings.TrimSpace(*outPath) == "" {
		return fmt.Errorf("%w: --out <path> is required and must be outside the future v2 target", ErrUsage)
	}

	managementKey, err := resolveSourceManagementKey(*keyFile)
	if err != nil {
		return err
	}

	result, capErr := upgradeservice.CaptureSourceCredentialInventory(ctx, upgradeservice.CaptureSourceInventoryOptions{
		SourceURL:           strings.TrimSpace(*sourceURL),
		SourceManagementKey: managementKey,
		OutputPath:          strings.TrimSpace(*outPath),
		TargetRoot:          strings.TrimSpace(*target),
	})
	if capErr != nil {
		safeMsg := scrubCaptureSecret(capErr.Error(), managementKey)
		output := captureSourceInventoryOutput{Error: safeMsg}
		var safeErr error = captureDisplayError{message: safeMsg, cause: capErr}
		if code, ok := upgradeservice.UpgradeErrorCodeOf(capErr); ok {
			output.ErrorCode = string(code)
			safeErr = upgradeservice.CodedError(code, safeMsg, safeErr)
		}
		if err := writeCaptureSourceInventoryOutput(stdout, *asJSON, output); err != nil {
			return fmt.Errorf("write source inventory capture summary: %w", err)
		}
		if output.ErrorCode != "" {
			return refuseTyped(stderr, safeErr)
		}
		return reportExternalConnectFailure(stderr, safeErr)
	}

	return writeCaptureSourceInventoryOutput(stdout, *asJSON, captureSourceInventoryOutput{Result: &result})
}

type captureDisplayError struct {
	message string
	cause   error
}

func (e captureDisplayError) Error() string { return e.message }
func (e captureDisplayError) Unwrap() error { return e.cause }

func resolveSourceManagementKey(keyFilePath string) (string, error) {
	if strings.TrimSpace(keyFilePath) != "" {
		return readManagementKeyFile(keyFilePath)
	}
	if envKey := strings.TrimSpace(os.Getenv("CPA_MANAGEMENT_KEY")); envKey != "" {
		return envKey, nil
	}
	return "", fmt.Errorf("%w: --source-management-key-file <path> or CPA_MANAGEMENT_KEY is required", ErrUsage)
}

func scrubCaptureSecret(message string, secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" || !strings.Contains(message, trimmed) {
		return message
	}
	return strings.ReplaceAll(message, trimmed, "[redacted]")
}

func writeCaptureSourceInventoryOutput(w io.Writer, asJSON bool, output captureSourceInventoryOutput) error {
	if asJSON {
		return json.NewEncoder(w).Encode(output)
	}
	var text bytes.Buffer
	if res := output.Result; res != nil {
		fmt.Fprintln(&text, "source credential inventory capture:")
		fmt.Fprintf(&text, "  capture id: %s\n", res.CaptureID)
		fmt.Fprintf(&text, "  source url: %s\n", res.SourceBaseURL)
		fmt.Fprintf(&text, "  total items: %d (oauth_file=%d, plugin_virtual=%d, skipped=%d, skipped_config_api_key=%d)\n",
			res.TotalItems, res.OAuthFileCount, res.PluginVirtualCount, res.SkippedCount, res.SkippedConfigAPIKeyCount)
		fmt.Fprintf(&text, "  sha256: %s\n", res.SHA256)
		if res.OutputPath != "" {
			fmt.Fprintf(&text, "  output path: %s\n", res.OutputPath)
		}
		fmt.Fprintf(&text, "  persisted to db: %t\n", res.PersistedToDB)
	} else if output.Error != "" {
		fmt.Fprintf(&text, "capture-source-inventory error: %s\n", output.Error)
	}
	_, err := text.WriteTo(w)
	return err
}
