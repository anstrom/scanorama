// Package cli provides command-line interface commands for the Scanorama network scanner.
package cli

const (
	// neverText is shown for a timestamp that has no value yet.
	neverText = "Never"

	cmdList   = "list"
	cmdStart  = "start"
	cmdStatus = "status"
	cmdScan   = "scan"

	methodTCP  = "tcp"
	methodARP  = "arp"
	methodICMP = "icmp"

	scanTypeConnect = "connect"
)

// payloadKeyName is the JSON key of a resource's name in API request bodies.
const payloadKeyName = "name"

// Keys the scan and schedule request bodies share.
const (
	payloadKeyNetworkID = "network_id"
	payloadKeyProfileID = "profile_id"
	payloadKeyMethod    = "method"
)

// timeFormatSeconds is how commands print a timestamp to the second.
const timeFormatSeconds = "2006-01-02 15:04:05"
