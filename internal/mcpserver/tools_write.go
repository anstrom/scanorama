package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
)

// Limits on write tool input.
const (
	// reasonPrefix marks a reason stored by this server, so the host panel
	// reads "Set by an assistant: …".
	reasonPrefix = "Set by an assistant: "
	// maxReasonRunes keeps the prefixed reason within the API's 500.
	maxReasonRunes     = 450
	maxReclassifyHosts = 25
	maxTagsPerCall     = 20
	maxNotesRunes      = 10000
	maxCustomNameRunes = 255
	// automatic is the device_type and OS value that hands a host back to
	// detection.
	automatic = "automatic"
)

// SetDeviceTypeInput is set_device_type's input.
type SetDeviceTypeInput struct {
	HostID     string `json:"host_id" jsonschema:"the host's UUID"`
	DeviceType string `json:"device_type" jsonschema:"the device type, or automatic to let the classifier decide"`
	Reason     string `json:"reason,omitempty" jsonschema:"the evidence the type rests on; required unless automatic"`
}

// SetOSInput is set_os's input.
type SetOSInput struct {
	HostID    string `json:"host_id" jsonschema:"the host's UUID"`
	Family    string `json:"family,omitempty" jsonschema:"the OS family; required unless automatic"`
	Name      string `json:"name,omitempty" jsonschema:"the full OS name, e.g. Apple tvOS"`
	Version   string `json:"version,omitempty" jsonschema:"the OS version, e.g. 17.4"`
	Automatic bool   `json:"automatic,omitempty" jsonschema:"clear a manual or confirmed OS; the detected one returns"`
	Reason    string `json:"reason,omitempty" jsonschema:"the evidence the OS rests on; required unless automatic"`
}

// SetCustomNameInput is set_custom_name's input.
type SetCustomNameInput struct {
	HostID string `json:"host_id" jsonschema:"the host's UUID"`
	Name   string `json:"name" jsonschema:"the display name; empty clears it"`
}

// TagsInput is add_tags' and remove_tags' input.
type TagsInput struct {
	HostID string   `json:"host_id" jsonschema:"the host's UUID"`
	Tags   []string `json:"tags" jsonschema:"the tags"`
}

// SetNotesInput is set_notes' input.
type SetNotesInput struct {
	HostID string `json:"host_id" jsonschema:"the host's UUID"`
	Notes  string `json:"notes" jsonschema:"the notes, replacing the current ones; empty clears them"`
}

// AppendNotesInput is append_notes' input.
type AppendNotesInput struct {
	HostID string `json:"host_id" jsonschema:"the host's UUID"`
	Text   string `json:"text" jsonschema:"the text to add on a new line after the current notes"`
}

// ReclassifyInput is reclassify's input.
type ReclassifyInput struct {
	HostIDs []string `json:"host_ids" jsonschema:"the hosts' UUIDs"`
}

// StartHostScanInput is start_host_scan's input.
type StartHostScanInput struct {
	HostID    string `json:"host_id" jsonschema:"the host's UUID"`
	ProfileID string `json:"profile_id,omitempty" jsonschema:"scan profile ID; omit for the Smart Scan's choice"`
}

func hostIDSchema(p map[string]*jsonschema.Schema) {
	p["host_id"].Format = "uuid"
}

func (t *tools) addWriteTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "set_device_type",
		Description: "Set a host's device type by hand, with the reason, or pass automatic to hand the host " +
			"back to the classifier. Scans never overwrite a manual or confirmed type. The reason is shown in " +
			"the host panel as \"Set by an assistant: ...\". Ask the user before calling.",
		Annotations: overwrite("Set device type"),
		InputSchema: schemaFor[SetDeviceTypeInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p[keyDeviceType].Enum = append(deviceTypeEnum(), automatic)
			p["reason"].MaxLength = intPtr(maxReasonRunes)
		}),
	}, t.setDeviceType)

	mcp.AddTool(s, &mcp.Tool{
		Name: "set_os",
		Description: "Set a host's OS by hand (family, name, version) with the reason, or pass automatic " +
			"to restore the detected OS. Scans keep a manual or confirmed OS, and the device type is reclassified. " +
			"Ask the user before calling.",
		Annotations: overwrite("Set OS"),
		InputSchema: schemaFor[SetOSInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["family"].Enum = osFamilyEnum()
			p["name"].MaxLength = intPtr(255)    //nolint:mnd // API limit
			p["version"].MaxLength = intPtr(100) //nolint:mnd // API limit
			p["reason"].MaxLength = intPtr(maxReasonRunes)
		}),
	}, t.setOS)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "set_custom_name",
		Description: "Set the name a host is shown with, or clear it with an empty name. Ask the user first.",
		Annotations: overwrite("Set custom name"),
		InputSchema: schemaFor[SetCustomNameInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["name"].MaxLength = intPtr(maxCustomNameRunes)
		}),
	}, t.setCustomName)

	tagSchema := schemaFor[TagsInput](func(p map[string]*jsonschema.Schema) {
		hostIDSchema(p)
		p["tags"].MinItems, p["tags"].MaxItems = intPtr(1), intPtr(maxTagsPerCall)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "add_tags",
		Description: "Add tags to a host; existing tags stay. Tags are stored in lowercase. Ask the user first.",
		Annotations: &mcp.ToolAnnotations{
			Title: "Add tags", DestructiveHint: additive, IdempotentHint: true, OpenWorldHint: closedWorld,
		},
		InputSchema: tagSchema,
	}, t.addTags)
	mcp.AddTool(s, &mcp.Tool{
		Name: "remove_tags",
		Description: "Remove tags from a host. A tag is matched, in any case, by how get_host or list_hosts " +
			"displays it, so stored tags that look alike, such as with one space and with two, are removed " +
			"together. The result counts the stored tags removed for each and lists the tags not found. " +
			"Ask the user first.",
		Annotations: overwrite("Remove tags"),
		InputSchema: tagSchema,
	}, t.removeTags)

	mcp.AddTool(s, &mcp.Tool{
		Name: "set_notes",
		Description: "Replace a host's free-form notes, or clear them with empty notes. To add to notes use " +
			"append_notes: get_host shows notes without their line breaks and cuts long ones, so writing them " +
			"back loses text. Replacing notes too long for get_host is refused. Ask the user first.",
		Annotations: overwrite("Set notes"),
		InputSchema: schemaFor[SetNotesInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["notes"].MaxLength = intPtr(maxNotesRunes)
		}),
	}, t.setNotes)
	mcp.AddTool(s, &mcp.Tool{
		Name: "append_notes",
		Description: "Add text on a new line after a host's free-form notes; the current notes stay as they " +
			"are. Ask the user first.",
		Annotations: &mcp.ToolAnnotations{
			Title: "Append notes", DestructiveHint: additive, OpenWorldHint: closedWorld,
		},
		InputSchema: schemaFor[AppendNotesInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["text"].MinLength, p["text"].MaxLength = intPtr(1), intPtr(maxNotesRunes)
		}),
	}, t.appendNotes)

	mcp.AddTool(s, &mcp.Tool{
		Name: "reclassify",
		Description: "Re-run the device type classifier now on hosts whose type is inferred, from their " +
			"stored evidence. Hosts with a manual or confirmed type are reported and left alone. Each host has its " +
			"own result or error. Ask the user first.",
		Annotations: overwrite("Reclassify"),
		InputSchema: schemaFor[ReclassifyInput](func(p map[string]*jsonschema.Schema) {
			p["host_ids"].MinItems, p["host_ids"].MaxItems = intPtr(1), intPtr(maxReclassifyHosts)
		}),
	}, t.reclassify)
}

func (t *tools) addScanTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "start_host_scan",
		Description: "Queue a scan of one host: with a profile ID, that profile's scan; without, the Smart " +
			"Scan's next step for what the host is missing. Hosts that are gone, or whose address another host " +
			"has taken over (ip_vacated), are refused. A scan sends traffic on the network. Ask the user first.",
		Annotations: &mcp.ToolAnnotations{Title: "Start host scan", DestructiveHint: additive},
		InputSchema: schemaFor[StartHostScanInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["profile_id"].MinLength = intPtr(1)
		}),
	}, t.startHostScan)
}

// validHostID checks a host ID before it goes into a URL path.
func validHostID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return fmt.Errorf("host_id %q is not a UUID", id)
	}
	return nil
}

// assistantReason checks a reason and marks it as an assistant's. It is
// cleaned like device text, since it often quotes it.
func assistantReason(reason string) (string, error) {
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		return "", fmt.Errorf("reason too long (max %d characters)", maxReasonRunes)
	}
	reason = cleanN(reason, maxReasonRunes)
	if reason == "" {
		return "", errors.New("reason is required: name the evidence the choice rests on")
	}
	return reasonPrefix + reason, nil
}

// writeResult reports the host after a change.
func writeResult(h *handlers.HostResponse) (*mcp.CallToolResult, any, error) {
	return result(struct {
		Host hostSummary `json:"host"`
	}{summarize(h)}, true)
}

// put sends a write for one host and returns the updated host.
func (t *tools) put(ctx context.Context, method, hostID, path string, body any) (*mcp.CallToolResult, any, error) {
	if err := validHostID(hostID); err != nil {
		return nil, nil, err
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	return t.write(ctx, method, hostID, path, body)
}

// write is put after its checks.
func (t *tools) write(ctx context.Context, method, hostID, path string, body any) (*mcp.CallToolResult, any, error) {
	var h handlers.HostResponse
	if err := t.c.send(ctx, method, "/hosts/"+hostID+path, body, &h); err != nil {
		return nil, nil, err
	}
	return writeResult(&h)
}

func (t *tools) setDeviceType(ctx context.Context, _ *mcp.CallToolRequest, in SetDeviceTypeInput) (
	*mcp.CallToolResult, any, error,
) {
	if in.DeviceType == automatic {
		if strings.TrimSpace(in.Reason) != "" {
			return nil, nil, errors.New("automatic takes no reason")
		}
		return t.put(ctx, http.MethodPut, in.HostID, "/device-type", map[string]any{keyDeviceType: nil})
	}
	reason, err := assistantReason(in.Reason)
	if err != nil {
		return nil, nil, err
	}
	return t.put(ctx, http.MethodPut, in.HostID, "/device-type",
		map[string]any{keyDeviceType: in.DeviceType, "reason": reason})
}

func (t *tools) setOS(ctx context.Context, _ *mcp.CallToolRequest, in SetOSInput) (
	*mcp.CallToolResult, any, error,
) {
	if in.Automatic {
		if in.Family != "" || in.Name != "" || in.Version != "" || strings.TrimSpace(in.Reason) != "" {
			return nil, nil, errors.New("automatic takes no family, name, version or reason")
		}
		return t.put(ctx, http.MethodPut, in.HostID, "/os", handlers.HostOSRequest{Automatic: true})
	}
	if in.Family == "" {
		return nil, nil, errors.New("family is required (or set automatic)")
	}
	reason, err := assistantReason(in.Reason)
	if err != nil {
		return nil, nil, err
	}
	return t.put(ctx, http.MethodPut, in.HostID, "/os", handlers.HostOSRequest{
		Family: in.Family, Name: in.Name, Version: in.Version, Reason: reason,
	})
}

func (t *tools) setCustomName(ctx context.Context, _ *mcp.CallToolRequest, in SetCustomNameInput) (
	*mcp.CallToolResult, any, error,
) {
	var name *string
	if n := strings.TrimSpace(in.Name); n != "" {
		name = &n
	}
	return t.put(ctx, http.MethodPatch, in.HostID, "/custom-name", handlers.CustomNameRequest{CustomName: name})
}

// errNoTags rejects a call whose tags are all blank.
var errNoTags = errors.New("tags must name at least one tag")

func (t *tools) addTags(ctx context.Context, _ *mcp.CallToolRequest, in TagsInput) (
	*mcp.CallToolResult, any, error,
) {
	// Sent as given; the API stores tags in lowercase. Cleaning is for what
	// assistants are shown: it drops characters that words are written with,
	// such as the zero-width non-joiner.
	tags := make([]string, 0, len(in.Tags))
	for _, tag := range in.Tags {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	if len(tags) == 0 {
		return nil, nil, errNoTags
	}
	return t.put(ctx, http.MethodPost, in.HostID, "/tags", map[string][]string{"tags": tags})
}

// tagRemoval is what remove_tags did with the tags asked for.
type tagRemoval struct {
	Removed  []tagCount `json:"removed"`
	NotFound []string   `json:"not_found"`
}

// tagCount is the number of stored tags that were shown as Tag.
type tagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

func (t *tools) removeTags(ctx context.Context, _ *mcp.CallToolRequest, in TagsInput) (
	*mcp.CallToolResult, any, error,
) {
	asked := uniqueClean(db.NormalizeHostTags(in.Tags))
	if len(asked) == 0 {
		return nil, nil, errNoTags
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	h, err := t.fetchHost(ctx, in.HostID)
	if err != nil {
		return nil, nil, err
	}
	// The assistant only sees cleaned text, which need not be the stored one,
	// and several stored tags can look the same. Send each stored spelling.
	var stored []string
	found := map[string]int{}
	for _, tag := range h.Tags {
		if shown := clean(db.NormalizeHostTag(tag)); slices.Contains(asked, shown) {
			stored = append(stored, tag)
			found[shown]++
		}
	}
	if len(stored) > 0 {
		var after handlers.HostResponse
		body := map[string][]string{"tags": stored}
		if err := t.c.send(ctx, http.MethodDelete, "/hosts/"+in.HostID+"/tags", body, &after); err != nil {
			return nil, nil, err
		}
		h = &after
	}
	left := cleanAll(db.NormalizeHostTags(h.Tags))
	done := tagRemoval{Removed: make([]tagCount, 0, len(asked)), NotFound: make([]string, 0, len(asked))}
	for _, tag := range asked {
		switch {
		case found[tag] == 0:
			done.NotFound = append(done.NotFound, tag)
		case slices.Contains(left, tag):
			return nil, nil, errors.New("a tag is still on the host: the tags changed while they were being " +
				"removed. Read the host again with get_host")
		default:
			done.Removed = append(done.Removed, tagCount{Tag: tag, Count: found[tag]})
		}
	}
	return result(struct {
		Host         hostSummary `json:"host"`
		UserSupplied tagRemoval  `json:"user_supplied"`
	}{summarize(h), done}, true)
}

func (t *tools) setNotes(ctx context.Context, _ *mcp.CallToolRequest, in SetNotesInput) (
	*mcp.CallToolResult, any, error,
) {
	res, out, err := t.changeNotes(ctx, in.HostID, func(current string) (string, error) {
		// Clearing is never a cut copy written back, so it is allowed.
		if in.Notes == "" {
			return "", nil
		}
		if notesCutOnRead(current) {
			return "", fmt.Errorf("refusing to replace these notes: they are longer than the %d characters "+
				"get_host shows, so the rest would be lost. Use append_notes to add to them, or let the user "+
				"edit them in Scanorama", maxNotesOutputRunes)
		}
		// Someone shortened the notes since: a cut copy would undo that.
		if t.cutNotes.has(in.HostID) {
			return "", errors.New("refusing to replace these notes: get_host last returned them cut, and they " +
				"have changed since. Read the host again with get_host first")
		}
		return in.Notes, nil
	})
	if err == nil && in.Notes == "" {
		t.cutNotes.set(in.HostID, false)
	}
	return res, out, err
}

func (t *tools) appendNotes(ctx context.Context, _ *mcp.CallToolRequest, in AppendNotesInput) (
	*mcp.CallToolResult, any, error,
) {
	if strings.TrimSpace(in.Text) == "" {
		return nil, nil, errors.New("text is required")
	}
	return t.changeNotes(ctx, in.HostID, func(current string) (string, error) {
		notes := current
		if notes != "" && !strings.HasSuffix(notes, "\n") {
			notes += "\n"
		}
		notes += in.Text
		if n := utf8.RuneCountInString(notes); n > maxNotesRunes {
			return "", fmt.Errorf("the notes would be %d characters long (max %d); nothing was added", n, maxNotesRunes)
		}
		return notes, nil
	})
}

// changeNotes replaces a host's notes with what change makes of the stored
// ones. Clients may run tools at the same time, so note changes take turns:
// otherwise two of them could read the same notes and one would be lost.
func (t *tools) changeNotes(
	ctx context.Context, hostID string, change func(current string) (string, error),
) (*mcp.CallToolResult, any, error) {
	if err := validHostID(hostID); err != nil {
		return nil, nil, err
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	t.notesMu.Lock()
	defer t.notesMu.Unlock()
	h, err := t.fetchHost(ctx, hostID)
	if err != nil {
		return nil, nil, err
	}
	notes, err := change(h.Notes)
	if err != nil {
		return nil, nil, err
	}
	return t.write(ctx, http.MethodPut, hostID, "", handlers.HostUpdateRequest{Notes: &notes})
}

// reclassifyOutcome is one host's result in reclassify.
type reclassifyOutcome struct {
	HostID string       `json:"host_id"`
	Host   *hostSummary `json:"host,omitempty"`
	Error  string       `json:"error,omitempty"`
}

// notAttempted is the outcome of the hosts after one that stopped the batch.
const notAttempted = "not attempted: an earlier host failed"

func (t *tools) reclassify(ctx context.Context, _ *mcp.CallToolRequest, in ReclassifyInput) (
	*mcp.CallToolResult, any, error,
) {
	for _, id := range in.HostIDs {
		if err := validHostID(id); err != nil {
			return nil, nil, err
		}
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	out := make([]reclassifyOutcome, 0, len(in.HostIDs))
	changed := false
	for i, id := range in.HostIDs {
		var h handlers.HostResponse
		err := t.c.send(ctx, http.MethodPost, "/hosts/"+id+"/device-type/reclassify", nil, &h)
		switch {
		case err == nil:
			changed = true
			s := summarize(&h)
			out = append(out, reclassifyOutcome{HostID: id, Host: &s})
		case isStatus(err, http.StatusConflict), isStatus(err, http.StatusNotFound):
			// Expected per host: a manual type, or an unknown ID.
			out = append(out, reclassifyOutcome{HostID: id, Error: err.Error()})
		case !changed:
			return nil, nil, err
		default:
			// Stop, but report the hosts already handled along with the rest.
			out = append(out, reclassifyOutcome{HostID: id, Error: err.Error()})
			for _, rest := range in.HostIDs[i+1:] {
				out = append(out, reclassifyOutcome{HostID: rest, Error: notAttempted})
			}
			return reclassifyResult(out)
		}
	}
	return reclassifyResult(out)
}

func reclassifyResult(out []reclassifyOutcome) (*mcp.CallToolResult, any, error) {
	return result(struct {
		Results []reclassifyOutcome `json:"results"`
	}{out}, true)
}

func (t *tools) startHostScan(ctx context.Context, _ *mcp.CallToolRequest, in StartHostScanInput) (
	*mcp.CallToolResult, any, error,
) {
	if err := validHostID(in.HostID); err != nil {
		return nil, nil, err
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	if in.ProfileID == "" {
		var trig struct {
			Queued  bool   `json:"queued"`
			ScanID  string `json:"scan_id,omitempty"`
			Message string `json:"message,omitempty"`
		}
		err := t.c.send(ctx, http.MethodPost, "/smart-scan/hosts/"+in.HostID+"/trigger", nil, &trig)
		if err != nil {
			return nil, nil, err
		}
		return result(trig, false)
	}

	h, err := t.fetchHost(ctx, in.HostID)
	if err != nil {
		return nil, nil, err
	}
	if h.IgnoreScanning {
		return nil, nil, errors.New("this host is excluded from scanning (ignore_scanning); " +
			"the user has to include it again first")
	}
	if h.IPVacated || h.Status == db.HostStatusGone {
		return nil, nil, fmt.Errorf("this host is gone: %s is only its last known address and may belong to "+
			"another device by now, so nothing was scanned", h.IPAddress)
	}
	hostID, err := uuid.Parse(in.HostID)
	if err != nil {
		return nil, nil, err
	}
	profile := in.ProfileID
	var scan handlers.ScanResponse
	err = t.c.send(ctx, http.MethodPost, "/scans", handlers.ScanRequest{
		Name:          "Assistant scan: " + h.IPAddress,
		Targets:       []string{h.IPAddress},
		TargetHostIDs: map[string]uuid.UUID{h.IPAddress: hostID},
		ProfileID:     &profile,
	}, &scan)
	if err != nil {
		return nil, nil, err
	}
	if err := t.c.send(ctx, http.MethodPost, "/scans/"+scan.ID.String()+"/start", nil, &scan); err != nil {
		return nil, nil, fmt.Errorf("scan %s was created but not started: %w", scan.ID, err)
	}
	return result(struct {
		Queued bool   `json:"queued"`
		ScanID string `json:"scan_id"`
		Status string `json:"status"`
	}{true, scan.ID.String(), scan.Status}, false)
}
