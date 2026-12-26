// Package cli provides command-line interface commands for the Scanorama network scanner.
package cli

const (
	// neverText is shown for a timestamp that has no value yet.
	neverText = "Never"

	cmdList   = "list"
	cmdStart  = "start"
	cmdStatus = "status"
	cmdScan   = "scan"

	scanTypeConnect = "connect"
)

// payloadKeyName is the JSON key of a resource's name in API request bodies.
const payloadKeyName = "name"

// Keys the scan and schedule request bodies share.
const (
	payloadKeyNetworkID = "network_id"
	payloadKeyProfileID = "profile_id"
	payloadKeyTargets   = "targets"
	payloadKeyMethod    = "method"
)

// timeFormatSeconds is how commands print a timestamp to the second.
const timeFormatSeconds = "2006-01-02 15:04:05"

// timeFormatZone is timeFormatSeconds with the time zone, for times that are
// read as the time of an event, such as a schedule's next run.
const timeFormatZone = timeFormatSeconds + " MST"

// scheduleListTimeFormat is timeFormatZone without the seconds, for a table.
const scheduleListTimeFormat = "2006-01-02 15:04 MST"
