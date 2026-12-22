package productrules

// osFamilyRules match the normalized os_family (lower-cased, see
// internal/osfamily). Families are coarse, so only iOS, which nmap reports
// for iPhones and iPads alike, scores here; the OS name tells iPadOS apart
// through textRules. Cisco IOS is normalized to Embedded, but rows stored
// before normalization may still say "IOS", hence the guard in scoreOS.
func osFamilyRules() map[string]Weights {
	return map[string]Weights{
		"ios": {Phone: 30, Tablet: 15},
	}
}

// osClassRules match the nmap osclass type of the best OS match
// (lower-cased). They are part of the OS guess, so osWeight discounts them
// like the OS name. Types spelled like a device type reuse its constant.
func osClassRules() map[string]Weights {
	return map[string]Weights{
		string(Router):     {Router: 30},
		"broadband router": {Router: 30},
		string(Switch):     {Switch: 30},
		"wap":              {AccessPoint: 30},
		string(Firewall):   {Firewall: 30},
		string(Printer):    {Printer: 30},
		"print server":     {Printer: 25},
		webcam:             {Camera: 30},
		"media device":     {TVMedia: 30},
		"game console":     {GameConsole: 30},
		string(Phone):      {Phone: 30},
		"voip phone":       {VoIP: 30},
		"voip adapter":     {VoIP: 30},
		"pbx":              {VoIP: 25},
		"storage-misc":     {NAS: 30},
		"power-device":     {IoT: 20},
	}
}

// portRules match an open port, keyed "port/protocol".
func portRules() map[string]Weights {
	return map[string]Weights{
		// Printers. 9100 is JetDirect raw printing but also Prometheus
		// node_exporter (the port catalog lists it as such), so on its own it
		// stays below Threshold and needs a second printer signal.
		"9100/tcp": {Printer: 25},
		"631/tcp":  {Printer: 25},
		"515/tcp":  {Printer: 25},
		"631/udp":  {Printer: 15},
		// Cameras.
		"37777/tcp": {Camera: 40},
		"34567/tcp": {Camera: 35},
		"554/tcp":   {Camera: 25},
		"8554/tcp":  {Camera: 15},
		// VoIP.
		"5060/tcp": {VoIP: 35},
		"5060/udp": {VoIP: 35},
		"5061/tcp": {VoIP: 35},
		// NAS and file service.
		"3260/tcp": {NAS: 25},
		"548/tcp":  {NAS: 15, Workstation: 5},
		"2049/tcp": {NAS: 15, Server: 10},
		"873/tcp":  {NAS: 10, Server: 5},
		// Hypervisors.
		"8006/tcp": {Hypervisor: 50},
		"902/tcp":  {Hypervisor: 45},
		// Windows hosts.
		"3389/tcp": {Workstation: 20, Server: 10},
		"445/tcp":  {Workstation: 10, Server: 5, NAS: 5},
		"139/tcp":  {Workstation: 5},
		"135/tcp":  {Workstation: 5},
		"5900/tcp": {Workstation: 10},
		"5985/tcp": {Server: 10},
		// Servers.
		"22/tcp":  {Server: 10},
		"88/tcp":  {Server: 25},
		"389/tcp": {Server: 20},
		"636/tcp": {Server: 20},
		"25/tcp":  {Server: 20},
		"587/tcp": {Server: 15},
		"993/tcp": {Server: 15},
		// Database ports carry the catalog category "database" too; a port
		// scores the higher of the two, so these rules hold the combined weight.
		"3306/tcp":  {Server: 30},
		"5432/tcp":  {Server: 30},
		"1433/tcp":  {Server: 30},
		"27017/tcp": {Server: 30},
		"6379/tcp":  {Server: 30},
		"53/tcp":    {Server: 10, Router: 10},
		"53/udp":    {Server: 10, Router: 10},
		// Routers, switches and firewalls.
		"8291/tcp": {Router: 55},
		"179/tcp":  {Router: 45},
		"8728/tcp": {Router: 40},
		"8729/tcp": {Router: 40},
		"67/udp":   {Router: 15},
		"23/tcp":   {Router: 10, Switch: 10, IoT: 5},
		"1900/udp": {Router: 10, TVMedia: 5},
		"161/udp":  {Router: 5, Switch: 5, Printer: 5},
		"500/udp":  {Firewall: 20, Router: 10},
		"4500/udp": {Firewall: 15, Router: 5},
		"1194/udp": {Firewall: 15, Router: 10},
		// Ubiquiti discovery: UniFi and airMAX access points, switches and
		// gateways all answer it, so it needs a second signal to pick one.
		"10001/udp": {AccessPoint: 30, Switch: 20, Router: 10},
		// TV and media.
		"8060/tcp": {TVMedia: 45},
		"1400/tcp": {TVMedia: 40},
		"8009/tcp": {TVMedia: 35},
		"8008/tcp": {TVMedia: 30},
		// Android TV remote protocol (v2 on 6466, pairing on 6467).
		"6466/tcp": {TVMedia: 40},
		"6467/tcp": {TVMedia: 40},
		// AirPlay: 7000 is the receiver, 7100 screen mirroring. Together they
		// clear Threshold and outweigh 62078, which Apple TVs open like iPhones;
		// macOS opens 7000 for its own AirPlay receiver too.
		"7000/tcp": {TVMedia: 20},
		"7100/tcp": {TVMedia: 30},
		// Weak media hints. 5000 is AirPlay on older Apple TVs, but also UPnP
		// and Synology DSM; 49152 is the first port UPnP stacks and AirPlay bind
		// (and Windows RPC); 4070 is Spotify Connect.
		"5000/tcp":  {TVMedia: 10, NAS: 10},
		"49152/tcp": {TVMedia: 10},
		"4070/tcp":  {TVMedia: 15},
		"3689/tcp":  {TVMedia: 15},
		"32400/tcp": {TVMedia: 15, Server: 15, NAS: 5},
		// Smart home and IoT.
		"8123/tcp":  {SmartHome: 45},
		"6053/tcp":  {SmartHome: 45},
		"6668/tcp":  {SmartHome: 40},
		"51826/tcp": {SmartHome: 35},
		"21064/tcp": {SmartHome: 30},
		"5683/udp":  {IoT: 35},
		"1883/tcp":  {IoT: 20, SmartHome: 10, Server: 5},
		"8883/tcp":  {IoT: 20, SmartHome: 10, Server: 5},
		// Energy. Modbus TCP is how inverters, batteries and meters are read,
		// but industrial controllers use it too, so it needs a second signal.
		"502/tcp": {Energy: 30},
		// Phones (Apple lockdownd / iTunes Wi-Fi sync).
		"62078/tcp": {Phone: 45, Tablet: 20},
		// Game consoles.
		"3074/tcp": {GameConsole: 35},
		"3074/udp": {GameConsole: 35},
		"9295/tcp": {GameConsole: 30},
	}
}

// categoryRules match the port_definitions.category of open ports. Each
// distinct category counts once per host. Categories are normalised to
// lower-case with '-' and ' ' replaced by '_'; unknown categories are
// ignored, so new catalog categories cost nothing until a rule names them.
func categoryRules() map[string]Weights {
	return map[string]Weights{
		"database":        {Server: 15},
		"email":           {Server: 15},
		"container":       {Server: 15},
		"devops":          {Server: 10},
		"monitoring":      {Server: 5},
		"windows":         {Workstation: 5, Server: 5},
		"virtualization":  {Hypervisor: 20},
		"storage":         {NAS: 20},
		"nas":             {NAS: 15},
		"file_sharing":    {NAS: 15},
		"iot":             {IoT: 20},
		"printing":        {Printer: 25},
		string(Printer):   {Printer: 25},
		"print":           {Printer: 25},
		string(Camera):    {Camera: 25},
		"surveillance":    {Camera: 25},
		"cctv":            {Camera: 25},
		"video":           {Camera: 15, TVMedia: 10},
		"media":           {TVMedia: 20},
		"streaming":       {TVMedia: 20},
		"multimedia":      {TVMedia: 20},
		"smart_home":      {SmartHome: 25},
		"smarthome":       {SmartHome: 25},
		"home_automation": {SmartHome: 25},
		"voip":            {VoIP: 25},
		"telephony":       {VoIP: 25},
		"gaming":          {GameConsole: 20},
		"game":            {GameConsole: 20},
		"routing":         {Router: 20},
		"vpn":             {Firewall: 10, Router: 5},
	}
}

// mdnsRules match DNS-SD service types a host advertises over mDNS, in
// normalised form ("_ipp._tcp").
func mdnsRules() map[string]Weights {
	return map[string]Weights{
		"_ipp._tcp":              {Printer: 50},
		"_ipps._tcp":             {Printer: 50},
		"_printer._tcp":          {Printer: 50},
		"_pdl-datastream._tcp":   {Printer: 50},
		"_scanner._tcp":          {Printer: 40},
		"_uscan._tcp":            {Printer: 40},
		"_axis-video._tcp":       {Camera: 55},
		"_rtsp._tcp":             {Camera: 20},
		"_googlecast._tcp":       {TVMedia: 45},
		"_androidtvremote2._tcp": {TVMedia: 50},
		"_sonos._tcp":            {TVMedia: 50},
		"_airplay._tcp":          {TVMedia: 40},
		"_amzn-wplay._tcp":       {TVMedia: 35},
		"_raop._tcp":             {TVMedia: 30},
		"_spotify-connect._tcp":  {TVMedia: 25},
		"_hap._tcp":              {SmartHome: 45},
		"_hap._udp":              {SmartHome: 45},
		"_matter._tcp":           {SmartHome: 45},
		"_matterc._udp":          {SmartHome: 45},
		"_hue._tcp":              {SmartHome: 45},
		"_esphomelib._tcp":       {SmartHome: 45},
		"_homekit._tcp":          {SmartHome: 40},
		"_home-assistant._tcp":   {SmartHome: 40},
		"_apple-mobdev2._tcp":    {Phone: 35, Tablet: 15},
		"_companion-link._tcp":   {Phone: 20, Tablet: 10},
		"_rdlink._tcp":           {Phone: 15},
		"_adisk._tcp":            {NAS: 30},
		"_smb._tcp":              {NAS: 15, Workstation: 5},
		"_afpovertcp._tcp":       {NAS: 15, Workstation: 5},
		"_workstation._tcp":      {Workstation: 30},
		"_rfb._tcp":              {Workstation: 15},
		"_nvstream._tcp":         {Workstation: 15},
		"_sip._udp":              {VoIP: 35},
	}
}

// OIDRule matches an SNMP sysObjectID under an enterprise OID prefix. Only
// the longest matching prefix applies, so a product-line prefix (HP
// printers, 1.3.6.1.4.1.11.2.3.9) overrides its vendor prefix (HP, .11).
type OIDRule struct {
	Prefix string
	Add    Weights
}

func oidRules() []OIDRule {
	return []OIDRule{
		{"1.3.6.1.4.1.9", Weights{Router: 25, Switch: 25}},        // Cisco
		{"1.3.6.1.4.1.14988", Weights{Router: 55}},                // MikroTik
		{"1.3.6.1.4.1.2636", Weights{Router: 45}},                 // Juniper
		{"1.3.6.1.4.1.41112", Weights{AccessPoint: 40}},           // Ubiquiti
		{"1.3.6.1.4.1.14823", Weights{AccessPoint: 45}},           // Aruba
		{"1.3.6.1.4.1.25053", Weights{AccessPoint: 50}},           // Ruckus
		{"1.3.6.1.4.1.29671", Weights{AccessPoint: 40}},           // Meraki
		{"1.3.6.1.4.1.4413", Weights{Switch: 40}},                 // Broadcom FASTPATH (EdgeSwitch, ...)
		{"1.3.6.1.4.1.4526", Weights{Switch: 30}},                 // Netgear
		{"1.3.6.1.4.1.11863", Weights{Switch: 25, Router: 15}},    // TP-Link
		{"1.3.6.1.4.1.890", Weights{Switch: 25, Router: 20}},      // Zyxel
		{"1.3.6.1.4.1.12356", Weights{Firewall: 60}},              // Fortinet
		{"1.3.6.1.4.1.25461", Weights{Firewall: 60}},              // Palo Alto
		{"1.3.6.1.4.1.8741", Weights{Firewall: 60}},               // SonicWall
		{"1.3.6.1.4.1.12325", Weights{Firewall: 40}},              // pfSense / bsnmpd
		{"1.3.6.1.4.1.6574", Weights{NAS: 60}},                    // Synology
		{"1.3.6.1.4.1.24681", Weights{NAS: 60}},                   // QNAP
		{"1.3.6.1.4.1.6876", Weights{Hypervisor: 55}},             // VMware
		{"1.3.6.1.4.1.11.2.3.9", Weights{Printer: 60}},            // HP printers
		{"1.3.6.1.4.1.11", Weights{Printer: 15, Switch: 15}},      // HP
		{"1.3.6.1.4.1.2435", Weights{Printer: 60}},                // Brother
		{"1.3.6.1.4.1.1602", Weights{Printer: 60}},                // Canon
		{"1.3.6.1.4.1.1248", Weights{Printer: 60}},                // Epson
		{"1.3.6.1.4.1.253", Weights{Printer: 60}},                 // Xerox
		{"1.3.6.1.4.1.367", Weights{Printer: 60}},                 // Ricoh
		{"1.3.6.1.4.1.641", Weights{Printer: 60}},                 // Lexmark
		{"1.3.6.1.4.1.1347", Weights{Printer: 60}},                // Kyocera
		{"1.3.6.1.4.1.39165", Weights{Camera: 60}},                // Hikvision
		{"1.3.6.1.4.1.368", Weights{Camera: 60}},                  // Axis
		{"1.3.6.1.4.1.318", Weights{IoT: 45}},                     // APC (UPS management cards)
		{"1.3.6.1.4.1.311", Weights{Workstation: 25, Server: 20}}, // Microsoft
		{"1.3.6.1.4.1.674", Weights{Server: 25, Switch: 10}},      // Dell
		{"1.3.6.1.4.1.8072", Weights{Server: 10}},                 // Net-SNMP (Linux/BSD)
	}
}
