// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file implements the groups subcommand with full CRUD and member management.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/olekukonko/tablewriter"
	"github.com/spf13/cobra"
)

// Groups command flag variables.
const (
	groupsEndpoint       = "/groups"
	groupsMembersPath    = "/hosts"
	groupsNoGroupsFound  = "No groups found."
	groupsNoMembersFound = "No members found."

	// groupMembersPageSize is the largest page the API serves.
	groupMembersPageSize = 100
	// groupMembersSparePages is how far a member list may run past what was
	// expected, because members are added while it is read, before the read
	// gives up.
	groupMembersSparePages = 10
)

var (
	groupsOutput      string
	groupsName        string
	groupsDescription string
	groupsColor       string
	groupsHosts       string
)

// hostGroup mirrors the server-side db.HostGroup for JSON decoding.
type hostGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color,omitempty"`
	MemberCount int    `json:"member_count"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// groupMember mirrors the server-side groupMemberResponse for JSON decoding.
type groupMember struct {
	ID        string `json:"id"`
	IPAddress string `json:"ip_address"`
	// Hostname is the stored hostname, DisplayName the name the host goes by:
	// its address, with the source ip, when it has none.
	Hostname          string `json:"hostname,omitempty"`
	DisplayName       string `json:"display_name,omitempty"`
	DisplayNameSource string `json:"display_name_source,omitempty"`
	Status            string `json:"status"`
	LastSeen          string `json:"last_seen"`
}

// groupsListResponse is the wire format for GET /groups.
type groupsListResponse struct {
	Groups []hostGroup `json:"groups"`
	Total  int         `json:"total"`
}

// groupsMemberRequest is the request body for add/remove member operations.
type groupsMemberRequest struct {
	HostIDs []string `json:"host_ids"`
}

// groupsMemberResponse is the answer to an add or remove member operation. The
// server sends only the field of the operation it performed: how many hosts it
// added to or removed from the group.
type groupsMemberResponse struct {
	Added   *int `json:"added"`
	Removed *int `json:"removed"`
}

// groupsCreateRequest is the request body for POST /groups.
type groupsCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
}

// groupsUpdateRequest is the request body for PUT /groups/{id}.
type groupsUpdateRequest struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
}

// ─── Command definitions ──────────────────────────────────────────────────────

var groupsCmd = &cobra.Command{
	Use:   "groups",
	Short: "Manage host groups",
	Long: `View and manage host groups. Groups allow you to organize discovered hosts
into logical collections for targeted scanning, dashboards, and reporting.

Examples:
  scanorama groups list
  scanorama groups create "Production" --description "Prod servers" --color "#FF0000"
  scanorama groups show <id>
  scanorama groups update <id> --name "Staging"
  scanorama groups delete <id>
  scanorama groups members <id>
  scanorama groups add-member <group-id> --hosts h1,h2
  scanorama groups remove-member <group-id> --hosts h1`,
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

var groupsListCmd = &cobra.Command{
	Use:     cmdList,
	Aliases: []string{"ls"},
	Short:   "List all host groups",
	Long: `List all host groups with member counts and metadata.

Examples:
  scanorama groups list
  scanorama groups list --output json`,
	Run: runGroupsList,
}

var groupsShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "Show a host group",
	Long: `Show detailed information about a specific host group.

Examples:
  scanorama groups show <id>
  scanorama groups show <id> --output json`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsShow,
}

var groupsCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a host group",
	Long: `Create a new host group.

Examples:
  scanorama groups create "Production"
  scanorama groups create "Staging" --description "Staging servers" --color "#00FF00"
  scanorama groups create "Lab" --output json`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsCreate,
}

var groupsUpdateCmd = &cobra.Command{
	Use:   "update <id>",
	Short: "Update a host group",
	Long: `Update an existing host group. At least one of --name, --description,
or --color must be provided.

Examples:
  scanorama groups update <id> --name "New Name"
  scanorama groups update <id> --description "Updated description" --color "#0000FF"`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsUpdate,
}

var groupsDeleteCmd = &cobra.Command{
	Use:     "delete <id>",
	Aliases: []string{"remove", "rm"},
	Short:   "Delete a host group",
	Long: `Delete a host group by ID.

Examples:
  scanorama groups delete <id>`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsDelete,
}

var groupsMembersCmd = &cobra.Command{
	Use:   "members <id>",
	Short: "List members of a host group",
	Long: `List all hosts that are members of the given group.

Examples:
  scanorama groups members <id>
  scanorama groups members <id> --output json`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsMembers,
}

var groupsAddMemberCmd = &cobra.Command{
	Use:   "add-member <group-id>",
	Short: "Add hosts to a group",
	Long: `Add one or more hosts to a host group.

Examples:
  scanorama groups add-member <group-id> --hosts <host-id1>,<host-id2>`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsAddMember,
}

var groupsRemoveMemberCmd = &cobra.Command{
	Use:   "remove-member <group-id>",
	Short: "Remove hosts from a group",
	Long: `Remove one or more hosts from a host group.

Examples:
  scanorama groups remove-member <group-id> --hosts <host-id1>,<host-id2>`,
	Args: cobra.ExactArgs(1),
	Run:  runGroupsRemoveMember,
}

// ─── Run handlers ─────────────────────────────────────────────────────────────

// The execute helpers print the error they return, mostly through
// WithAPIClient, so the run handlers only set the exit status.

func runGroupsList(cmd *cobra.Command, args []string) {
	if err := executeGroupsList(); err != nil {
		os.Exit(1)
	}
}

func runGroupsShow(cmd *cobra.Command, args []string) {
	if err := executeGroupsShow(args[0]); err != nil {
		os.Exit(1)
	}
}

func runGroupsCreate(cmd *cobra.Command, args []string) {
	if err := executeGroupsCreate(args[0]); err != nil {
		os.Exit(1)
	}
}

func runGroupsUpdate(cmd *cobra.Command, args []string) {
	if err := executeGroupsUpdate(args[0]); err != nil {
		os.Exit(1)
	}
}

func runGroupsDelete(cmd *cobra.Command, args []string) {
	if err := executeGroupsDelete(args[0]); err != nil {
		os.Exit(1)
	}
}

func runGroupsMembers(cmd *cobra.Command, args []string) {
	if err := executeGroupsMembers(args[0]); err != nil {
		os.Exit(1)
	}
}

func runGroupsAddMember(cmd *cobra.Command, args []string) {
	if err := executeGroupsMemberChange(args[0], true); err != nil {
		os.Exit(1)
	}
}

func runGroupsRemoveMember(cmd *cobra.Command, args []string) {
	if err := executeGroupsMemberChange(args[0], false); err != nil {
		os.Exit(1)
	}
}

// ─── Execute helpers ──────────────────────────────────────────────────────────

func executeGroupsList() error {
	return WithAPIClient("list groups", func(client *APIClient) error {
		resp, err := client.Get(groupsEndpoint)
		if err != nil {
			return err
		}

		if err := requireFields(resp, "groups"); err != nil {
			return err
		}

		groups, err := decodeGroupsList(resp.Data)
		if err != nil {
			return err
		}

		if groupsOutput == outputFormatJSON {
			displayGroupsJSON(groups)
		} else {
			displayGroupsTable(groups)
		}
		return nil
	})
}

func executeGroupsShow(id string) error {
	return WithAPIClient("show group", func(client *APIClient) error {
		endpoint, err := endpointWithID(groupsEndpoint, id)
		if err != nil {
			return err
		}
		resp, err := client.Get(endpoint)
		if err != nil {
			return err
		}

		if err := requireFields(resp, "id"); err != nil {
			return err
		}

		group, err := decodeGroup(resp.Data)
		if err != nil {
			return err
		}

		if groupsOutput == outputFormatJSON {
			displayGroupsJSON([]hostGroup{group})
		} else {
			displayGroupsTable([]hostGroup{group})
		}
		return nil
	})
}

func executeGroupsCreate(name string) error {
	return WithAPIClient("create group", func(client *APIClient) error {
		payload := groupsCreateRequest{
			Name:        name,
			Description: groupsDescription,
			Color:       groupsColor,
		}

		resp, err := client.Post(groupsEndpoint, payload)
		if err != nil {
			return err
		}

		if err := requireFields(resp, "id"); err != nil {
			return err
		}

		group, err := decodeGroup(resp.Data)
		if err != nil {
			return err
		}

		if groupsOutput == outputFormatJSON {
			displayGroupsJSON([]hostGroup{group})
		} else {
			fmt.Printf("Group created: %s (%s)\n", group.Name, group.ID)
		}
		return nil
	})
}

func executeGroupsUpdate(id string) error {
	return WithAPIClient("update group", func(client *APIClient) error {
		payload := groupsUpdateRequest{
			Name:        groupsName,
			Description: groupsDescription,
			Color:       groupsColor,
		}

		if payload.Name == "" && payload.Description == "" && payload.Color == "" {
			return fmt.Errorf("at least one of --name, --description, or --color must be provided")
		}

		endpoint, err := endpointWithID(groupsEndpoint, id)
		if err != nil {
			return err
		}
		resp, err := client.Put(endpoint, payload)
		if err != nil {
			return err
		}

		if err := requireFields(resp, "id"); err != nil {
			return err
		}

		group, err := decodeGroup(resp.Data)
		if err != nil {
			return err
		}

		fmt.Printf("Group updated: %s (%s)\n", group.Name, group.ID)
		return nil
	})
}

func executeGroupsDelete(id string) error {
	return WithAPIClient("delete group", func(client *APIClient) error {
		endpoint, err := endpointWithID(groupsEndpoint, id)
		if err != nil {
			return err
		}
		_, err = client.Delete(endpoint)
		if err != nil {
			return err
		}
		fmt.Printf("Group %s deleted successfully.\n", id)
		return nil
	})
}

func executeGroupsMembers(id string) error {
	return WithAPIClient("list group members", func(client *APIClient) error {
		members, err := fetchGroupMembers(client, id)
		if err != nil {
			return err
		}

		if groupsOutput == outputFormatJSON {
			displayGroupMembersJSON(members)
		} else {
			displayGroupMembersTable(members)
		}
		return nil
	})
}

// fetchGroupMembers returns every member of a group, following the API's
// pagination. A membership that changes between two pages shifts the later
// ones, so a member already listed is not listed again. A server whose page
// count never matches its pages gets an error, not an endless read: the read
// stops after too many pages of repeats, or too far past the first count.
func fetchGroupMembers(client *APIClient, groupID string) ([]groupMember, error) {
	endpoint, err := endpointWithID(groupsEndpoint, groupID)
	if err != nil {
		return nil, err
	}
	members := make([]groupMember, 0)
	seen := make(map[string]bool)
	firstTotalPages, repeatPages := 0, 0
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(groupMembersPageSize))

		resp, err := client.Get(endpoint + groupsMembersPath + "?" + query.Encode())
		if err != nil {
			return nil, err
		}
		var body struct {
			Data       []groupMember `json:"data"`
			Pagination struct {
				TotalPages int `json:"total_pages"`
			} `json:"pagination"`
		}
		if err := decodeBody(resp, &body); err != nil {
			return nil, err
		}
		listed := len(members)
		for i := range body.Data {
			if !seen[body.Data[i].ID] {
				seen[body.Data[i].ID] = true
				members = append(members, body.Data[i])
			}
		}
		if page >= body.Pagination.TotalPages || len(body.Data) == 0 {
			return members, nil
		}
		if page == 1 {
			firstTotalPages = body.Pagination.TotalPages
		}
		if len(members) == listed {
			repeatPages++
		}
		if repeatPages > groupMembersSparePages || page >= firstTotalPages+groupMembersSparePages {
			return nil, fmt.Errorf("the member list did not end after %d pages: "+
				"the group is changing quickly or the server reports a wrong page count", page)
		}
	}
}

func executeGroupsMemberChange(groupID string, add bool) error {
	operation := "remove hosts from group"
	if add {
		operation = "add hosts to group"
	}

	// Checked before there is a client: it needs no server.
	if groupsHosts == "" {
		err := errors.New("--hosts flag is required")
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return err
	}
	hostIDs := splitHosts(groupsHosts)

	return WithAPIClient(operation, func(client *APIClient) error {
		endpoint, err := endpointWithID(groupsEndpoint, groupID)
		if err != nil {
			return err
		}
		endpoint += groupsMembersPath
		payload := groupsMemberRequest{HostIDs: hostIDs}

		var resp *APIResponse
		if add {
			resp, err = client.Post(endpoint, payload)
		} else {
			resp, err = client.DeleteWithBody(endpoint, payload)
		}
		if err != nil {
			// The client may itself refuse a success response it cannot read.
			// An error status or a failed connection is reported as it is.
			var unusable *responseError
			if errors.As(err, &unusable) {
				return unknownMemberCountError(groupID, err)
			}
			return err
		}

		requested := distinctHostCount(hostIDs)
		changed, err := decodeMemberCount(resp, add, requested)
		if err != nil {
			return unknownMemberCountError(groupID, err)
		}
		fmt.Println(memberChangeMessage(groupID, add, changed, requested))
		return nil
	})
}

// unknownMemberCountError reports a member change whose success response does
// not say how many hosts it changed. Such a response may come from something
// other than the server, a proxy for one, so the change may or may not be made.
func unknownMemberCountError(groupID string, err error) error {
	return fmt.Errorf("the request may have been applied, but how many hosts changed is unknown, "+
		"check with 'scanorama groups members %s': %w", groupID, err)
}

// decodeMemberCount reads how many hosts an add or remove member operation
// changed, out of the requested ones. A response without a possible count is an
// error, not a count of zero.
func decodeMemberCount(resp *APIResponse, add bool, requested int) (int, error) {
	var body groupsMemberResponse
	if err := decodeBody(resp, &body); err != nil {
		return 0, err
	}

	count, field := body.Removed, "removed"
	if add {
		count, field = body.Added, "added"
	}
	if count == nil || *count < 0 || *count > requested {
		return 0, fmt.Errorf("the API response has no usable %q count", field)
	}
	return *count, nil
}

// memberChangeMessage says how many hosts an add or remove member operation
// changed, and how many of the requested ones it left as they were.
func memberChangeMessage(groupID string, add bool, changed, requested int) string {
	done, unchanged := "removed from", "not in the group"
	if add {
		done, unchanged = "added to", "already in the group"
	}

	message := fmt.Sprintf("%d host(s) %s group %s", changed, done, groupID)
	if rest := requested - changed; rest > 0 {
		message += fmt.Sprintf("; %d %s", rest, unchanged)
	}
	return message + "."
}

// distinctHostCount returns how many different hosts ids names. The server
// reads them as UUIDs, so two spellings of one UUID are the same host.
func distinctHostCount(ids []string) int {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if parsed, err := uuid.Parse(id); err == nil {
			id = parsed.String()
		}
		seen[id] = true
	}
	return len(seen)
}

// splitHosts parses a comma-separated list of host IDs.
func splitHosts(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// ─── Decode helpers ───────────────────────────────────────────────────────────

func decodeGroupsList(data interface{}) ([]hostGroup, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("failed to encode response: %w", err)
	}

	var resp groupsListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("failed to decode groups list: %w", err)
	}

	if resp.Groups == nil {
		return make([]hostGroup, 0), nil
	}
	return resp.Groups, nil
}

func decodeGroup(data interface{}) (hostGroup, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return hostGroup{}, fmt.Errorf("failed to encode response: %w", err)
	}

	var g hostGroup
	if err := json.Unmarshal(raw, &g); err != nil {
		return hostGroup{}, fmt.Errorf("failed to decode group: %w", err)
	}
	return g, nil
}

// ─── Display helpers ──────────────────────────────────────────────────────────

// displayGroupsTable renders groups in a tabular format.
func displayGroupsTable(groups []hostGroup) {
	if len(groups) == 0 {
		fmt.Println(groupsNoGroupsFound)
		return
	}

	table := tablewriter.NewWriter(os.Stdout)
	table.Header("ID", "NAME", "DESCRIPTION", "COLOR", "MEMBERS", "CREATED")

	for i := range groups {
		g := &groups[i]
		_ = table.Append([]string{
			g.ID,
			g.Name,
			// The "..." of a cut comes on top of the limit in this table.
			cutText(g.Description, maxDescriptionLength, maxDescriptionLength),
			g.Color,
			fmt.Sprintf("%d", g.MemberCount),
			g.CreatedAt,
		})
	}

	_ = table.Render()
}

// displayGroupsJSON renders groups as a JSON object with a count field.
func displayGroupsJSON(groups []hostGroup) {
	if groups == nil {
		groups = make([]hostGroup, 0)
	}

	output := struct {
		Groups []hostGroup `json:"groups"`
		Count  int         `json:"count"`
	}{
		Groups: groups,
		Count:  len(groups),
	}

	jsonData, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling JSON: %v\n", err)
		return
	}

	fmt.Println(string(jsonData))
}

// displayGroupMembersTable renders group members in a tabular format.
func displayGroupMembersTable(members []groupMember) {
	if len(members) == 0 {
		fmt.Println(groupsNoMembersFound)
		return
	}

	table := tablewriter.NewWriter(os.Stdout)
	table.Header("ID", "IP ADDRESS", "NAME", "STATUS", "LAST SEEN")

	for i := range members {
		m := &members[i]
		name := m.DisplayName
		if m.DisplayNameSource == "ip" {
			name = "" // the address has its own column
		}
		_ = table.Append([]string{
			m.ID,
			m.IPAddress,
			name,
			m.Status,
			m.LastSeen,
		})
	}

	_ = table.Render()
}

// displayGroupMembersJSON renders group members as a JSON object with a count field.
func displayGroupMembersJSON(members []groupMember) {
	if members == nil {
		members = make([]groupMember, 0)
	}

	output := struct {
		Members []groupMember `json:"members"`
		Count   int           `json:"count"`
	}{
		Members: members,
		Count:   len(members),
	}

	jsonData, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling JSON: %v\n", err)
		return
	}

	fmt.Println(string(jsonData))
}

// ─── Init ─────────────────────────────────────────────────────────────────────

func init() {
	rootCmd.AddCommand(groupsCmd)

	groupsCmd.AddCommand(groupsListCmd)
	groupsCmd.AddCommand(groupsShowCmd)
	groupsCmd.AddCommand(groupsCreateCmd)
	groupsCmd.AddCommand(groupsUpdateCmd)
	groupsCmd.AddCommand(groupsDeleteCmd)
	groupsCmd.AddCommand(groupsMembersCmd)
	groupsCmd.AddCommand(groupsAddMemberCmd)
	groupsCmd.AddCommand(groupsRemoveMemberCmd)

	// list flags
	addOutputFlag(groupsListCmd, &groupsOutput)

	// show flags
	addOutputFlag(groupsShowCmd, &groupsOutput)

	// create flags
	groupsCreateCmd.Flags().StringVar(&groupsDescription, "description", "", "Group description")
	groupsCreateCmd.Flags().StringVar(&groupsColor, "color", "", "Group color as a hex value (e.g. #FF0000)")
	addOutputFlag(groupsCreateCmd, &groupsOutput)

	// update flags
	groupsUpdateCmd.Flags().StringVar(&groupsName, "name", "", "New group name")
	groupsUpdateCmd.Flags().StringVar(&groupsDescription, "description", "", "New group description")
	groupsUpdateCmd.Flags().StringVar(&groupsColor, "color", "", "New group color as a hex value")

	// members flags
	addOutputFlag(groupsMembersCmd, &groupsOutput)

	// add-member / remove-member flags
	groupsAddMemberCmd.Flags().StringVar(&groupsHosts, "hosts", "", "Comma-separated list of host IDs (required)")
	groupsRemoveMemberCmd.Flags().StringVar(&groupsHosts, "hosts", "", "Comma-separated list of host IDs (required)")

	if err := groupsAddMemberCmd.MarkFlagRequired("hosts"); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to mark hosts flag as required: %v\n", err)
	}
	if err := groupsRemoveMemberCmd.MarkFlagRequired("hosts"); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to mark hosts flag as required: %v\n", err)
	}
}
