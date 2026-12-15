// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/spf13/cobra"
)

const (
	// Schedule management constants.
	scheduleArgsCount       = 3  // required args for add-discovery command
	cronFieldCount          = 5  // fields in a cron expression
	scheduleSeparatorLength = 85 // characters for schedule list separator
	scheduleDetailSeparator = 50 // characters for schedule detail separator
	maxJobNameLength        = 20 // max job name length before truncation
	// Display text constants
	yesText           = "Yes"
	outputFormatJSON  = "json"
	schedulesEndpoint = "/schedules"
	// API endpoint for server-computed next-run.
	nextRunEndpoint = "/schedules/%s/next-run"
	// schedulesPageSize is the largest page the API serves.
	schedulesPageSize = 100

	scheduleTypeDiscovery = "discovery"
	scheduleTypeScan      = "scan"
)

// scheduleCmd represents the schedule command.
var scheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Manage scheduled jobs",
	Long: `Manage scheduled discovery and scan jobs using cron expressions.
You can add, list, and remove scheduled jobs that will run automatically
at specified intervals. A job runs against a registered network (see
'scanorama networks').

These commands talk to the Scanorama API server.`,
	Example: `  scanorama schedule list
  scanorama schedule add-discovery "weekly-sweep" "0 2 * * 0" office
  scanorama schedule add-scan "daily-live" "0 */6 * * *" --network office --live-hosts
  scanorama schedule remove "weekly-sweep"`,
}

// scheduleListCmd represents the schedule list command.
var scheduleListCmd = &cobra.Command{
	Use:   cmdList,
	Short: "List all scheduled jobs",
	Long: `Display all currently scheduled jobs with their schedules,
next run times, and job details.`,
	Run: runScheduleList,
}

// scheduleAddDiscoveryCmd represents the schedule add-discovery command.
var scheduleAddDiscoveryCmd = &cobra.Command{
	Use:   "add-discovery [name] [cron] [network]",
	Short: "Add a scheduled discovery job",
	Long: `Add a new scheduled discovery job that will run at specified intervals.
The cron expression follows standard cron format (minute hour day month weekday).
The network is the name or CIDR of a registered network.`,
	Example: `  scanorama schedule add-discovery "weekly-sweep" "0 2 * * 0" office
  scanorama schedule add-discovery "daily-local" "0 1 * * *" "192.168.0.0/16"
  scanorama schedule add-discovery "hourly-arp" "0 * * * *" lab --method arp`,
	Args: cobra.ExactArgs(scheduleArgsCount),
	Run:  runScheduleAddDiscovery,
}

// scheduleAddScanCmd represents the schedule add-scan command.
var scheduleAddScanCmd = &cobra.Command{
	Use:   "add-scan [name] [cron]",
	Short: "Add a scheduled scan job",
	Long: `Add a new scheduled scan job that will run at specified intervals.
Each run scans the hosts of one registered network, optionally only those
last seen up or of one OS family. Ports and scan type come from the profile:
the one given, or the best match for each host.`,
	Example: `  scanorama schedule add-scan "daily-live" "0 */6 * * *" --network office --live-hosts
  scanorama schedule add-scan "weekly-servers" "0 3 * * 1" --network dmz --profile linux-server
  scanorama schedule add-scan "nightly-windows" "0 22 * * *" --network office --os-family windows`,
	Args: cobra.ExactArgs(2),
	Run:  runScheduleAddScan,
}

// scheduleRemoveCmd represents the schedule remove command.
var scheduleRemoveCmd = &cobra.Command{
	Use:   "remove [name]",
	Short: "Remove a scheduled job",
	Long: `Remove a scheduled job by name. The job will no longer
run automatically after removal.`,
	Example: `  scanorama schedule remove "weekly-sweep"
  scanorama schedule remove "daily-live"`,
	Args: cobra.ExactArgs(1),
	Run:  runScheduleRemove,
}

// scheduleShowCmd represents the schedule show command.
var scheduleShowCmd = &cobra.Command{
	Use:   "show [name]",
	Short: "Show details of a scheduled job",
	Long: `Display detailed information about a specific scheduled job
including its configuration, schedule, and execution history.`,
	Example: `  scanorama schedule show "weekly-sweep"
  scanorama schedule show "daily-live"`,
	Args: cobra.ExactArgs(1),
	Run:  runScheduleShow,
}

var (
	// Flags for add-scan command.
	scheduleNetwork   string
	scheduleLiveHosts bool
	scheduleProfile   string
	scheduleOSFamily  string

	// Flags for add-discovery command.
	scheduleDetectOS bool
	scheduleMethod   string

	// Output format flags.
	scheduleListOutput string
	scheduleShowOutput string
)

func init() {
	rootCmd.AddCommand(scheduleCmd)
	scheduleCmd.AddCommand(scheduleListCmd)
	scheduleCmd.AddCommand(scheduleAddDiscoveryCmd)
	scheduleCmd.AddCommand(scheduleAddScanCmd)
	scheduleCmd.AddCommand(scheduleRemoveCmd)
	scheduleCmd.AddCommand(scheduleShowCmd)

	// Flags for add-scan command
	scheduleAddScanCmd.Flags().StringVar(&scheduleNetwork, "network", "",
		"Name or CIDR of the registered network whose hosts are scanned (required)")
	scheduleAddScanCmd.Flags().BoolVar(&scheduleLiveHosts, "live-hosts", false,
		"Scan only the hosts last seen up")
	scheduleAddScanCmd.Flags().StringVar(&scheduleProfile, "profile", "",
		"Scan profile to use; by default one is chosen per host")
	scheduleAddScanCmd.Flags().StringVar(&scheduleOSFamily, "os-family", "", "Scan only hosts of this OS family")
	if err := scheduleAddScanCmd.MarkFlagRequired("network"); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to mark network flag as required: %v\n", err)
	}

	// Flags for add-discovery command
	scheduleAddDiscoveryCmd.Flags().BoolVar(&scheduleDetectOS, "detect-os", false, "Enable OS detection")
	scheduleAddDiscoveryCmd.Flags().StringVar(&scheduleMethod, "method", "",
		"Discovery method: tcp, ping, arp or icmp (default: the network's own method)")

	// Output format flags
	scheduleListCmd.Flags().StringVarP(&scheduleListOutput, "output", "o", "table", "Output format (table, json)")
	scheduleShowCmd.Flags().StringVarP(&scheduleShowOutput, "output", "o", "table", "Output format (table, json)")
}

func runScheduleList(cmd *cobra.Command, _ []string) {
	runScheduleCommand(cmd, "list schedules", func(client *APIClient, _ io.Writer) error {
		jobs, err := fetchScheduledJobs(client)
		if err != nil {
			return err
		}
		if scheduleListOutput == outputFormatJSON {
			displayScheduledJobsJSON(jobs)
			return nil
		}
		displayScheduledJobs(jobs)
		return nil
	})
}

func runScheduleAddDiscovery(cmd *cobra.Command, args []string) {
	name, cronExpr, network := args[0], args[1], args[2]
	if err := validateCronExpression(cronExpr); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid cron expression '%s': %v\n", cronExpr, err)
		os.Exit(1)
	}
	runScheduleCommand(cmd, "create schedule", func(client *APIClient, out io.Writer) error {
		return scheduleAdd(client, out, &scheduleSpec{
			Name: name, CronExpr: cronExpr, Type: scheduleTypeDiscovery, Network: network,
			Method: scheduleMethod, DetectOS: scheduleDetectOS,
		})
	})
}

func runScheduleAddScan(cmd *cobra.Command, args []string) {
	name, cronExpr := args[0], args[1]
	if err := validateCronExpression(cronExpr); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid cron expression '%s': %v\n", cronExpr, err)
		os.Exit(1)
	}
	runScheduleCommand(cmd, "create schedule", func(client *APIClient, out io.Writer) error {
		spec := &scheduleSpec{
			Name: name, CronExpr: cronExpr, Type: scheduleTypeScan, Network: scheduleNetwork,
			LiveHosts: scheduleLiveHosts, Profile: scheduleProfile,
		}
		if scheduleOSFamily != "" {
			spec.OSFamily = []string{scheduleOSFamily}
		}
		return scheduleAdd(client, out, spec)
	})
}

func runScheduleRemove(cmd *cobra.Command, args []string) {
	runScheduleCommand(cmd, "remove schedule", func(client *APIClient, out io.Writer) error {
		return scheduleRemove(client, out, args[0])
	})
}

func runScheduleShow(cmd *cobra.Command, args []string) {
	runScheduleCommand(cmd, "show schedule", func(client *APIClient, _ io.Writer) error {
		job, err := findScheduledJob(client, args[0])
		if err != nil {
			return err
		}
		if scheduleShowOutput == outputFormatJSON {
			displayScheduledJobDetailsJSON(job, fetchServerNextRun(client, job.ID))
			return nil
		}
		displayScheduledJobDetails(job)
		return nil
	})
}

// runScheduleCommand runs fn against the API and exits non-zero on failure.
func runScheduleCommand(cmd *cobra.Command, operation string, fn func(*APIClient, io.Writer) error) {
	client := mustCreateAPIClient()
	if err := fn(client, cmd.OutOrStdout()); err != nil {
		reportCommandError(cmd.ErrOrStderr(), operation, err)
		os.Exit(1)
	}
}

// ScheduledJob represents a scheduled job.
type ScheduledJob struct {
	ID        string
	Name      string
	JobType   string
	CronExpr  string
	IsActive  bool
	CreatedAt time.Time
	LastRun   *time.Time
	NextRun   time.Time
	Config    map[string]interface{}
}

// scheduleSpec is what the add commands collect before calling the API.
type scheduleSpec struct {
	Name     string
	CronExpr string
	Type     string
	// Network is the name or CIDR of a registered network.
	Network string
	// Discovery schedules.
	Method   string
	DetectOS bool
	// Scan schedules.
	LiveHosts bool
	Profile   string
	OSFamily  []string
}

// apiSchedule is a schedule as the API returns it.
type apiSchedule struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Type      string     `json:"type"`
	CronExpr  string     `json:"cron_expr"`
	Enabled   bool       `json:"enabled"`
	CreatedAt time.Time  `json:"created_at"`
	LastRun   *time.Time `json:"last_run"`
	NextRun   *time.Time `json:"next_run"`

	NetworkID     string   `json:"network_id"`
	Method        string   `json:"method"`
	DetectOS      bool     `json:"detect_os"`
	LiveHostsOnly bool     `json:"live_hosts_only"`
	ProfileID     string   `json:"profile_id"`
	OSFamily      []string `json:"os_family"`
}

// scheduleSettingOrder is the order `schedule show` prints a job's settings.
var scheduleSettingOrder = []string{
	payloadKeyNetworkID, payloadKeyMethod, "detect_os", "live_hosts_only", payloadKeyProfileID, "os_family",
}

var scheduleSettingLabels = map[string]string{
	payloadKeyNetworkID: "Network ID", payloadKeyMethod: "Method", "detect_os": "OS Detection",
	"live_hosts_only": "Live Hosts Only", payloadKeyProfileID: "Profile", "os_family": "OS Family",
}

// settings returns what the job runs against, leaving out what is unset.
func (s *apiSchedule) settings() map[string]interface{} {
	settings := make(map[string]interface{})
	if s.NetworkID != "" {
		settings[payloadKeyNetworkID] = s.NetworkID
	}
	if s.Method != "" {
		settings[payloadKeyMethod] = s.Method
	}
	if s.DetectOS {
		settings["detect_os"] = true
	}
	if s.LiveHostsOnly {
		settings["live_hosts_only"] = true
	}
	if s.ProfileID != "" {
		settings[payloadKeyProfileID] = s.ProfileID
	}
	if len(s.OSFamily) > 0 {
		settings["os_family"] = strings.Join(s.OSFamily, ", ")
	}
	return settings
}

// toScheduledJob converts an API schedule for display. When the server has
// not computed a next run yet, it is derived from the cron expression.
func (s *apiSchedule) toScheduledJob() ScheduledJob {
	job := ScheduledJob{
		ID: s.ID, Name: s.Name, JobType: s.Type, CronExpr: s.CronExpr, IsActive: s.Enabled,
		CreatedAt: s.CreatedAt, LastRun: s.LastRun, Config: s.settings(),
	}
	if s.NextRun != nil {
		job.NextRun = *s.NextRun
	} else {
		job.NextRun = getNextRunTime(s.CronExpr)
	}
	return job
}

// fetchScheduledJobs returns every schedule, following the API's pagination.
func fetchScheduledJobs(client *APIClient) ([]ScheduledJob, error) {
	jobs := make([]ScheduledJob, 0)
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(schedulesPageSize))

		resp, err := client.Get(schedulesEndpoint + "?" + query.Encode())
		if err != nil {
			return nil, err
		}
		var body struct {
			Data       []apiSchedule `json:"data"`
			Pagination struct {
				TotalPages int `json:"total_pages"`
			} `json:"pagination"`
		}
		if err := decodeBody(resp, &body); err != nil {
			return nil, err
		}
		for i := range body.Data {
			jobs = append(jobs, body.Data[i].toScheduledJob())
		}
		if page >= body.Pagination.TotalPages || len(body.Data) == 0 {
			return jobs, nil
		}
	}
}

// findScheduledJob returns the one schedule with the given name.
func findScheduledJob(client *APIClient, name string) (*ScheduledJob, error) {
	jobs, err := fetchScheduledJobs(client)
	if err != nil {
		return nil, err
	}
	var matches []*ScheduledJob
	for i := range jobs {
		if jobs[i].Name == name {
			matches = append(matches, &jobs[i])
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("scheduled job '%s' not found", name)
	case 1:
		return matches[0], nil
	default:
		return nil, fmt.Errorf("%d scheduled jobs are named '%s'; remove the duplicates in the web UI",
			len(matches), name)
	}
}

// resolveScheduleNetwork returns the registered network with the given name
// or CIDR. A schedule runs against a network, so it must exist first.
func resolveScheduleNetwork(client *APIClient, nameOrCIDR string) (*apiNetwork, error) {
	if nameOrCIDR == "" {
		return nil, fmt.Errorf("a network is required: give the name or CIDR of a registered network")
	}
	// 192.168.1.5/24 names the network 192.168.1.0/24.
	cidr := nameOrCIDR
	if _, ipnet, err := net.ParseCIDR(nameOrCIDR); err == nil {
		cidr = ipnet.String()
	}

	networks, err := fetchNetworks(client, true, "")
	if err != nil {
		return nil, err
	}
	// A name wins over a CIDR, so a network cannot be hidden by another
	// network's odd name.
	for i := range networks {
		if networks[i].Name == nameOrCIDR {
			return &networks[i], nil
		}
	}
	for i := range networks {
		if networks[i].CIDR == cidr {
			return &networks[i], nil
		}
	}
	return nil, fmt.Errorf("network '%s' is not registered; add it with 'scanorama networks add' first", nameOrCIDR)
}

func scheduleAdd(client *APIClient, out io.Writer, spec *scheduleSpec) error {
	network, err := resolveScheduleNetwork(client, spec.Network)
	if err != nil {
		return err
	}
	// A profile that does not exist would make every run skip every host.
	if spec.Type == scheduleTypeScan && spec.Profile != "" {
		profile, err := findProfile(client, spec.Profile)
		if err != nil {
			return err
		}
		spec.Profile = profile.ID
	}

	if _, err := client.Post(schedulesEndpoint, scheduleRequestBody(spec, network.ID)); err != nil {
		return err
	}
	printScheduleCreated(out, spec, network)
	return nil
}

// scheduleRequestBody builds the POST /schedules body for the job type.
func scheduleRequestBody(spec *scheduleSpec, networkID string) map[string]interface{} {
	body := map[string]interface{}{
		payloadKeyName:      spec.Name,
		"cron_expr":         spec.CronExpr,
		"type":              spec.Type,
		payloadKeyNetworkID: networkID,
		"enabled":           true,
	}
	if spec.Type == scheduleTypeDiscovery {
		if spec.Method != "" {
			body[payloadKeyMethod] = spec.Method
		}
		body["detect_os"] = spec.DetectOS
		return body
	}
	body["live_hosts_only"] = spec.LiveHosts
	if spec.Profile != "" {
		body[payloadKeyProfileID] = spec.Profile
	}
	if len(spec.OSFamily) > 0 {
		body["os_family"] = spec.OSFamily
	}
	return body
}

func printScheduleCreated(out io.Writer, spec *scheduleSpec, network *apiNetwork) {
	outf(out, "Successfully created scheduled %s job '%s'\n", spec.Type, spec.Name)
	outf(out, "Schedule: %s (next run: %s)\n", spec.CronExpr, getNextRunTime(spec.CronExpr))
	outf(out, "Network: %s (%s)\n", network.Name, network.CIDR)
	if !network.IsActive {
		outf(out, "Warning: network '%s' is disabled, so the job is skipped until it is enabled\n", network.Name)
	}
	if spec.Method != "" {
		outf(out, "Method: %s\n", spec.Method)
	}
	if spec.DetectOS {
		outln(out, "OS Detection: enabled")
	}
	if spec.LiveHosts {
		outln(out, "Hosts: live hosts only")
	}
	if spec.Profile != "" {
		outf(out, "Profile: %s\n", spec.Profile)
	}
	outln(out, "The scheduler loads its jobs when the server starts: restart the server for this job to run.")
}

func scheduleRemove(client *APIClient, out io.Writer, name string) error {
	job, err := findScheduledJob(client, name)
	if err != nil {
		return err
	}
	if _, err := client.Delete(schedulesEndpoint + "/" + url.PathEscape(job.ID)); err != nil {
		return err
	}
	outf(out, "Successfully removed scheduled job '%s'\n", name)
	outln(out, "A running server keeps the job until it is restarted.")
	return nil
}

func displayScheduledJobs(jobs []ScheduledJob) {
	if len(jobs) == 0 {
		fmt.Println("No scheduled jobs found")
		return
	}

	fmt.Printf("Found %d scheduled job(s):\n\n", len(jobs))
	fmt.Printf("%-20s %-12s %-15s %-8s %-18s %s\n",
		"Name", "Type", "Schedule", "Active", "Next Run", "Last Run")
	fmt.Println(strings.Repeat("-", scheduleSeparatorLength))

	for i := range jobs {
		job := &jobs[i]
		activeStr := "No"
		if job.IsActive {
			activeStr = yesText
		}

		nextRunStr := job.NextRun.Format("2006-01-02 15:04")

		lastRunStr := neverText
		if job.LastRun != nil {
			lastRunStr = job.LastRun.Format("2006-01-02 15:04")
		}

		fmt.Printf("%-20s %-12s %-15s %-8s %-18s %s\n",
			truncateString(job.Name, maxJobNameLength),
			job.JobType,
			job.CronExpr,
			activeStr,
			nextRunStr,
			lastRunStr)
	}
}

func displayScheduledJobDetails(job *ScheduledJob) {
	fmt.Printf("Scheduled Job Details: %s\n", job.Name)
	fmt.Println(strings.Repeat("=", scheduleDetailSeparator))
	fmt.Printf("ID: %s\n", job.ID)
	fmt.Printf("Job Type: %s\n", job.JobType)
	fmt.Printf("Cron Expression: %s\n", job.CronExpr)
	fmt.Printf("Enabled: %t\n", job.IsActive)
	fmt.Printf("Created: %s\n", job.CreatedAt.Format("2006-01-02 15:04:05"))
	if job.LastRun != nil {
		fmt.Printf("Last Run: %s\n", job.LastRun.Format("2006-01-02 15:04:05"))
	} else {
		fmt.Println("Last Run: Never")
	}
	fmt.Printf("Next Run: %s\n", job.NextRun.Format("2006-01-02 15:04:05"))
	for _, key := range scheduleSettingOrder {
		if value, ok := job.Config[key]; ok {
			fmt.Printf("%s: %v\n", scheduleSettingLabels[key], value)
		}
	}
}

func validateCronExpression(cronExpr string) error {
	parts := strings.Fields(cronExpr)
	if len(parts) != cronFieldCount {
		return fmt.Errorf("cron expression must have 5 fields (minute hour day month weekday)")
	}
	return nil
}

// getNextRunTime parses a standard cron expression and returns the next
// scheduled time after now. Returns the zero time if the expression is invalid.
func getNextRunTime(cronExpr string) time.Time {
	schedule, err := cron.ParseStandard(cronExpr)
	if err != nil {
		return time.Time{}
	}
	return schedule.Next(time.Now())
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

// fetchServerNextRun asks the server when the schedule fires next. It returns
// nil when the server cannot say, and the caller falls back to the value it has.
func fetchServerNextRun(client *APIClient, jobID string) *time.Time {
	resp, err := client.Get(fmt.Sprintf(nextRunEndpoint, url.PathEscape(jobID)))
	if err != nil {
		return nil
	}
	var body struct {
		NextRun *time.Time `json:"next_run"`
	}
	if err := decodeBody(resp, &body); err != nil {
		return nil
	}
	return body.NextRun
}

// scheduledJobJSON is the wire representation of a scheduled job for JSON output.
type scheduledJobJSON struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	JobType   string     `json:"job_type"`
	CronExpr  string     `json:"cron_expr"`
	IsActive  bool       `json:"is_active"`
	CreatedAt time.Time  `json:"created_at"`
	LastRun   *time.Time `json:"last_run"`
	NextRun   time.Time  `json:"next_run"`
}

func toScheduledJobJSON(job *ScheduledJob, serverNextRun *time.Time) scheduledJobJSON {
	nextRun := job.NextRun
	if serverNextRun != nil {
		nextRun = *serverNextRun
	}

	return scheduledJobJSON{
		ID:        job.ID,
		Name:      job.Name,
		JobType:   job.JobType,
		CronExpr:  job.CronExpr,
		IsActive:  job.IsActive,
		CreatedAt: job.CreatedAt,
		LastRun:   job.LastRun,
		NextRun:   nextRun,
	}
}

// displayScheduledJobsJSON emits the job list as JSON: {"jobs":[...],"count":N}.
func displayScheduledJobsJSON(jobs []ScheduledJob) {
	items := make([]scheduledJobJSON, len(jobs))
	for i := range jobs {
		items[i] = toScheduledJobJSON(&jobs[i], nil)
	}

	output := struct {
		Jobs  []scheduledJobJSON `json:"jobs"`
		Count int                `json:"count"`
	}{
		Jobs:  items,
		Count: len(items),
	}

	jsonData, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling JSON: %v\n", err)
		return
	}

	fmt.Println(string(jsonData))
}

// displayScheduledJobDetailsJSON emits a single job as JSON. When serverNextRun
// is non-nil, the server-computed value overrides the locally computed NextRun.
func displayScheduledJobDetailsJSON(job *ScheduledJob, serverNextRun *time.Time) {
	item := toScheduledJobJSON(job, serverNextRun)

	jsonData, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling JSON: %v\n", err)
		return
	}

	fmt.Println(string(jsonData))
}
