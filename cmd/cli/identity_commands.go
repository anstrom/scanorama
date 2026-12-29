package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

const (
	decisionsPath       = "/identity/decisions"
	rulesPath           = "/local-rules"
	catalogProductsPath = "/catalog/products"
)

func init() {
	var page int
	history := &cobra.Command{
		Use: "decisions HOST_UUID", Short: "Read one page of identity decisions, newest first (private JSON)",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if page < 1 {
				return errors.New("page must be positive")
			}
			return hostIdentityRequest(cmd, args[0], decisionsPath+"?page="+strconv.Itoa(page), nil)
		},
	}
	history.Flags().IntVar(&page, "page", 1, "History page")
	hostsCmd.AddCommand(history, &cobra.Command{
		Use: "identity HOST_UUID", Short: "Read the resolved hardware, OS and endpoint software as JSON",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return hostIdentityRequest(cmd, args[0], "", nil)
		},
	}, &cobra.Command{
		Use: "decide HOST_UUID FILE", Short: "Record one JSON identity decision including supersedes",
		Long: "Record one JSON decision. Include supersedes with the IDs being replaced, or []. " +
			"To select an OS, use kind os, host scope and a known family. " +
			"Optionally include a product_id or label and a version.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := readRequestObject(cmd, args[1])
			if err != nil {
				return err
			}
			return hostIdentityRequest(cmd, args[0], decisionsPath, body)
		},
	})
	rootCmd.AddCommand(newRulesCommand(), &cobra.Command{
		Use: "catalog [PRODUCT_ID]", Short: "Read the scoped product catalog or a product and its public rules as JSON",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := catalogProductsPath
			if len(args) > 0 {
				var err error
				path, err = endpointWithID(path, args[0])
				if err != nil {
					return err
				}
			}
			return inventoryJSON(cmd, path, nil, "revision")
		},
	})
}

func newRulesCommand() *cobra.Command {
	rules := &cobra.Command{Use: "local-rules", Short: "Read local rules and preview private changes (private JSON)"}
	rules.AddCommand(&cobra.Command{
		Use: "list", Short: "List rules, permissions and diagnostics",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return inventoryJSON(cmd, rulesPath, nil, "revision") },
	}, &cobra.Command{
		Use: "lookup HOST_UUID", Short: "Show resolved identity, rule matches and candidates", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return err
			}
			return inventoryJSON(cmd, rulesPath+"/hosts/"+id.String(), nil, "revision")
		},
	}, &cobra.Command{
		Use: "preview FILE", Short: "Compare host identities for a JSON rule change", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := readRequestObject(cmd, args[0])
			if err != nil {
				return err
			}
			return inventoryJSON(cmd, rulesPath+"/preview", body, "handle")
		},
	}, &cobra.Command{
		Use: "confirm HANDLE", Short: "Save the exact reviewed preview once", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return inventoryJSON(cmd, rulesPath+"/confirm", map[string]string{"handle": args[0]}, "revision")
		},
	})
	return rules
}

func readRequestObject(cmd *cobra.Command, path string) (json.RawMessage, error) {
	cmd.SilenceUsage = true
	body, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	if !json.Valid(body) || !strings.HasPrefix(strings.TrimSpace(string(body)), "{") {
		return nil, errors.New("expected one JSON request object")
	}
	return body, nil
}

func hostIdentityRequest(cmd *cobra.Command, host, suffix string, body any) error {
	id, err := uuid.Parse(host)
	if err != nil {
		return err
	}
	path := hostsEndpoint + "/" + id.String() + suffix
	if suffix != "" && body == nil {
		return inventoryJSON(cmd, path, nil, "data")
	}
	return inventoryJSON(cmd, path, body, "identity")
}

func inventoryJSON(cmd *cobra.Command, path string, body any, field string) error {
	cmd.SilenceUsage = true
	client, err := NewAPIClient()
	if err != nil {
		return err
	}
	return requestInventory(client, cmd.OutOrStdout(), path, body, field)
}

func requestInventory(client *APIClient, out io.Writer, path string, body any, field string) error {
	var resp *APIResponse
	var err error
	if body == nil {
		resp, err = client.Get(path)
	} else {
		resp, err = client.Post(path, body)
	}
	if err != nil {
		var apiErr *APIError
		if field == "identity" && errors.As(err, &apiErr) && apiErr.StatusCode == StatusConflict {
			var conflict struct {
				IDs []string `json:"current_decision_ids"`
			}
			if json.Unmarshal(apiErr.Response.Raw, &conflict) == nil && conflict.IDs != nil {
				return fmt.Errorf("%w. Review the host before retrying. Current decision IDs %q", err, conflict.IDs)
			}
		}
		return err
	}
	if err := requireFields(resp, field); err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if field == "identity" {
		var host hostRecord
		if err := decodeBody(resp, &host); err != nil {
			return err
		}
		return encoder.Encode(host.Identity)
	}
	return encoder.Encode(resp.Raw)
}
