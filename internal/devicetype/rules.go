package devicetype

// Rule tables for the classifier. Each entry adds points to one or more types
// when its signal is present. Weights are tuned so that one strong signal
// (a printer-only port, a camera vendor, a RouterOS banner) clears Threshold
// alone, while weak or ambiguous signals (Linux, SSH, an Apple MAC) need
// corroboration from another source.

// weights maps a device type to the points a matching rule adds.
type weights map[Type]int

// keywordRule fires when any of its keywords occurs in the signal text as a
// whole word (case-insensitive).
type keywordRule struct {
	keywords []string
	add      weights
}

// vendorRules match the MAC OUI vendor name (e.g. "Hangzhou Hikvision Digital
// Technology Co.,Ltd.").
//
//nolint:goconst // keyword tables repeat brand names on purpose
var vendorRules = []keywordRule{
	// Cameras.
	{[]string{"hikvision", "dahua", "axis communications", "reolink", "foscam", "vivotek", "mobotix"},
		weights{Camera: 50}},
	{[]string{"hanwha", "amcrest", "uniview", "wyze"}, weights{Camera: 45}},
	// Printers.
	{[]string{"lexmark", "xerox", "kyocera"}, weights{Printer: 50}},
	{[]string{"brother", "ricoh", "konica minolta", "zebra technologies"}, weights{Printer: 45}},
	{[]string{"seiko epson", "epson"}, weights{Printer: 40}},
	{[]string{"canon"}, weights{Printer: 35}},
	{[]string{"hp inc", "hewlett packard", "hewlett-packard"}, weights{Printer: 20, Workstation: 10, Server: 10}},
	// NAS.
	{[]string{"synology", "qnap", "asustor"}, weights{NAS: 50}},
	{[]string{"terramaster", "drobo"}, weights{NAS: 45}},
	{[]string{"buffalo"}, weights{NAS: 25, Router: 10}},
	{[]string{"western digital"}, weights{NAS: 20}},
	// Routers and gateways.
	{[]string{"mikrotik", "routerboard", "draytek", "avm audiovisuelles"}, weights{Router: 45}},
	{[]string{"arris", "technicolor", "sagemcom"}, weights{Router: 35}},
	{[]string{"juniper"}, weights{Router: 30, Switch: 10}},
	{[]string{"netgear", "zyxel"}, weights{Router: 25, Switch: 10}},
	{[]string{"tp-link"}, weights{Router: 20, AccessPoint: 10, SmartHome: 10}},
	{[]string{"cisco"}, weights{Router: 20, Switch: 20}},
	{[]string{"asustek"}, weights{Router: 10, Workstation: 15}},
	// Access points.
	{[]string{"ruckus"}, weights{AccessPoint: 45}},
	{[]string{"aruba", "cambium"}, weights{AccessPoint: 40}},
	{[]string{"meraki", "eero"}, weights{AccessPoint: 35, Router: 15}},
	{[]string{"ubiquiti"}, weights{AccessPoint: 30, Router: 15, Switch: 10}},
	// Firewalls.
	{[]string{"fortinet", "palo alto", "sonicwall", "watchguard", "netgate"}, weights{Firewall: 50}},
	{[]string{"check point", "sophos"}, weights{Firewall: 40}},
	// Virtual NICs: the host is a VM guest, which is a server more often than not.
	{[]string{"vmware", "proxmox server solutions"}, weights{Server: 25}},
	{[]string{"xensource"}, weights{Server: 20}},
	{[]string{"parallels"}, weights{Workstation: 15}},
	// Servers and PCs.
	{[]string{"super micro", "supermicro"}, weights{Server: 35}},
	{[]string{"dell"}, weights{Workstation: 15, Server: 10}},
	{[]string{"lenovo"}, weights{Workstation: 20, Laptop: 10}},
	{[]string{"intel corporate"}, weights{Workstation: 15, Laptop: 10}},
	// Phones and tablets.
	{[]string{"oneplus", "oppo", "vivo mobile", "motorola mobility"}, weights{Phone: 40}},
	{[]string{"htc"}, weights{Phone: 30}},
	{[]string{"xiaomi"}, weights{Phone: 25, SmartHome: 15}},
	{[]string{"samsung electronics"}, weights{Phone: 20, TVMedia: 15, Tablet: 10}},
	{[]string{"huawei"}, weights{Phone: 15, Router: 15}},
	{[]string{"apple"}, weights{Phone: 15, Tablet: 10, Workstation: 10, Laptop: 10}},
	{[]string{"google"}, weights{Phone: 15, TVMedia: 15, SmartHome: 15}},
	// TV and media.
	{[]string{"sonos", "roku"}, weights{TVMedia: 55}},
	{[]string{"vizio"}, weights{TVMedia: 50}},
	{[]string{"bose"}, weights{TVMedia: 45}},
	{[]string{"devialet"}, weights{TVMedia: 50}},
	{[]string{"hisense", "denon", "sound united"}, weights{TVMedia: 40}},
	{[]string{"lg electronics", "tcl"}, weights{TVMedia: 30}},
	{[]string{"yamaha"}, weights{TVMedia: 25}},
	{[]string{"nvidia"}, weights{TVMedia: 20, Workstation: 10}},
	// Game consoles.
	{[]string{"nintendo", "sony interactive"}, weights{GameConsole: 55}},
	{[]string{"valve"}, weights{GameConsole: 40}},
	// Appliances. BSH (Bosch, Siemens, Gaggenau, Neff, Thermador) and Miele
	// are brand defaults: 45 clears Threshold alone, but a product-specific
	// rule or a distinctive port outweighs it. Bare "bosch" and "siemens"
	// are left out: Bosch Security Systems makes cameras and Siemens makes
	// industrial controllers.
	{[]string{"bsh hausgeräte", "bsh hausgeraete", "bsh home appliances", "miele"}, weights{Appliance: 45}},
	{[]string{"electrolux", "whirlpool", "irobot", "roborock", "ecovacs", "dreame"}, weights{Appliance: 45}},
	// Climate.
	{[]string{"mill international", "adax", "glamox", "nibe", "daikin", "tado", "netatmo", "ecobee"},
		weights{Climate: 45}},
	{[]string{"mitsubishi electric"}, weights{Climate: 30}},
	// Energy.
	{[]string{"easee", "zaptec", "fronius", "sma solar", "solaredge", "victron", "enphase"}, weights{Energy: 50}},
	{[]string{"tesla"}, weights{Energy: 35}},
	// Smart home.
	{[]string{"signify", "philips lighting", "lifx", "nest labs", "allterco", "shelly", "athom"},
		weights{SmartHome: 50}},
	{[]string{"tuya", "itead", "lumi united", "aqara"}, weights{SmartHome: 45}},
	{[]string{"ikea"}, weights{SmartHome: 40}},
	{[]string{"belkin"}, weights{SmartHome: 25, Router: 10}},
	{[]string{"amazon technologies"}, weights{SmartHome: 25, TVMedia: 20}},
	// Generic IoT.
	{[]string{"espressif"}, weights{IoT: 40, SmartHome: 10}},
	{[]string{"american power conversion", "schneider electric"}, weights{IoT: 35}},
	{[]string{"texas instruments", "silicon labs", "silicon laboratories"}, weights{IoT: 25}},
	{[]string{"murata"}, weights{IoT: 20}},
	{[]string{"raspberry pi"}, weights{IoT: 20, Server: 15}},
	// VoIP.
	{[]string{"polycom", "yealink", "grandstream", "snom"}, weights{VoIP: 55}},
	{[]string{"fanvil"}, weights{VoIP: 50}},
	{[]string{"avaya", "mitel", "gigaset"}, weights{VoIP: 45}},
}

// textRules match free text describing the host: nmap OS family and name,
// SNMP sysDescr and service banners.
//
//nolint:goconst // keyword tables repeat brand names on purpose
var textRules = []keywordRule{
	// Routers.
	// MikroTik RouterOS, not a misspelling of "routers".
	{[]string{"routeros", "openwrt", "dd-wrt", "edgerouter", "fritz!os", "fritz!box"}, //nolint:misspell
		weights{Router: 50}},
	{[]string{"mikrotik", "edgeos", "vyos"}, weights{Router: 45}},
	{[]string{"junos"}, weights{Router: 40}},
	{[]string{"cisco ios"}, weights{Router: 30, Switch: 25}},
	{[]string{"dropbear"}, weights{Router: 10, IoT: 10}},
	// Switches.
	{[]string{"catalyst", "procurve"}, weights{Switch: 50}},
	{[]string{"extremexos", "comware"}, weights{Switch: 45}},
	{[]string{"switch", "nexus"}, weights{Switch: 35}},
	// Access points.
	{[]string{"aironet"}, weights{AccessPoint: 50}},
	{[]string{"access point", "wireless ap", "unifi ap"}, weights{AccessPoint: 45}},
	{[]string{"airos", "unifi"}, weights{AccessPoint: 30}},
	// Firewalls.
	{[]string{"fortigate", "fortios", "pan-os", "pfsense", "opnsense", "sonicwall"}, weights{Firewall: 60}},
	{[]string{"cisco asa", "cisco adaptive security", "watchguard"}, weights{Firewall: 55}},
	{[]string{"palo alto"}, weights{Firewall: 50}},
	{[]string{"check point", "checkpoint", "sophos"}, weights{Firewall: 40}},
	// Hypervisors.
	{[]string{"esxi", "vmware esx", "vmware authentication daemon"}, weights{Hypervisor: 60}},
	{[]string{"proxmox", "pve-manager", "pve-api-daemon"}, weights{Hypervisor: 55}},
	{[]string{"xenserver", "xcp-ng", "citrix hypervisor"}, weights{Hypervisor: 50}},
	{[]string{"hyper-v", "oracle vm server"}, weights{Hypervisor: 45}},
	// NAS.
	{[]string{"synology", "diskstation", "qnap", "truenas", "freenas", "readynas", "asustor", "terramaster"},
		weights{NAS: 55}},
	{[]string{"unraid", "openmediavault"}, weights{NAS: 50}},
	{[]string{"samba"}, weights{NAS: 10, Server: 10}},
	// Printers.
	{[]string{"laserjet", "officejet", "jetdirect", "bizhub", "imagerunner"}, weights{Printer: 60}},
	{[]string{"deskjet", "pagewide"}, weights{Printer: 55}},
	{[]string{"kyocera", "lexmark", "xerox"}, weights{Printer: 50}},
	{[]string{"printer", "ricoh", "konica minolta"}, weights{Printer: 45}},
	{[]string{"epson"}, weights{Printer: 35}},
	{[]string{"brother"}, weights{Printer: 30}},
	{[]string{"cups"}, weights{Printer: 20}},
	// Cameras.
	{[]string{"hikvision", "ip camera", "network camera"}, weights{Camera: 55}},
	{[]string{"dahua", "dnvrs-webs", "reolink", "amcrest", "foscam"}, weights{Camera: 50}},
	{[]string{"webcam", "app-webs"}, weights{Camera: 45}},
	{[]string{"camera"}, weights{Camera: 40}},
	{[]string{"nvr", "dvr"}, weights{Camera: 30}},
	{[]string{"goahead"}, weights{Camera: 15, IoT: 15}},
	// Phones and tablets.
	{[]string{"iphone"}, weights{Phone: 55}},
	{[]string{"ipad", "ipados"}, weights{Tablet: 55}},
	// There is no wearable type; a watch is a personal mobile device.
	{[]string{"watchos", "apple watch"}, weights{Phone: 45}},
	{[]string{"android"}, weights{Phone: 35, Tablet: 10}},
	// TV and media.
	{[]string{"apple tv", "tvos", "chromecast", "android tv", "google tv", "sonos"}, weights{TVMedia: 55}},
	{[]string{"roku", "bravia", "fire tv", "firetv"}, weights{TVMedia: 50}},
	{[]string{"webos"}, weights{TVMedia: 40}},
	{[]string{"tizen", "kodi", "roonserver", "roon labs"}, weights{TVMedia: 35}},
	// Game consoles.
	{[]string{"playstation", "xbox", "nintendo"}, weights{GameConsole: 60}},
	{[]string{"steamos"}, weights{GameConsole: 40}},
	// Smart home.
	{[]string{"philips hue", "hue bridge", "shelly", "tasmota"}, weights{SmartHome: 55}},
	{[]string{"home assistant", "homeassistant", "esphome", "smartthings", "sonoff"}, weights{SmartHome: 50}},
	{[]string{"openhab", "homey", "tuya"}, weights{SmartHome: 45}},
	{[]string{"zigbee2mqtt"}, weights{SmartHome: 40}},
	// Energy.
	{[]string{"fronius", "solaredge", "enphase", "victron", "sunny webbox", "sunny boy"}, weights{Energy: 50}},
	// IoT.
	{[]string{"esp8266", "esp32"}, weights{IoT: 50}},
	{[]string{"espressif"}, weights{IoT: 45}},
	{[]string{"contiki", "network management card"}, weights{IoT: 40}},
	{[]string{"freertos"}, weights{IoT: 35}},
	{[]string{"lwip"}, weights{IoT: 25}},
	{[]string{"embedded"}, weights{IoT: 15}},
	// VoIP.
	{[]string{"polycom", "yealink", "grandstream", "cisco ip phone"}, weights{VoIP: 55}},
	{[]string{"snom", "ip phone", "sip phone"}, weights{VoIP: 50}},
	{[]string{"avaya", "mitel"}, weights{VoIP: 45}},
	{[]string{"asterisk", "freepbx", "3cx"}, weights{VoIP: 40}},
	// Servers.
	{[]string{"windows server"}, weights{Server: 45}},
	{[]string{"microsoft sql server"}, weights{Server: 25}},
	{[]string{"microsoft-iis"}, weights{Server: 25}},
	{[]string{"postgresql", "mysql", "mariadb"}, weights{Server: 15}},
	{[]string{"freebsd", "openbsd", "netbsd", "solaris"}, weights{Server: 15}},
	{[]string{"linux", "nginx", "apache"}, weights{Server: 10}},
	// Workstations.
	{[]string{"windows"}, weights{Workstation: 30}},
	{[]string{"mac os x", "macos", "os x"}, weights{Workstation: 30, Laptop: 10}},
	{[]string{"darwin"}, weights{Workstation: 15}},
}

// titleRules match HTTP page titles (the <title> of a device's web UI).
// Appliances that open only port 80 often name the product there, so a
// title is a strong signal; the text rules do not see titles (see
// scoreBannersAndTitles).
var titleRules = []keywordRule{
	// Routers. LuCI/OpenWrt titles are not scored here: they are OpenWrt
	// evidence for scoreOpenWrt, which tells routers from access points.
	// MikroTik's page is "RouterOS router configuration page", not a misspelling.
	{[]string{"routeros", "dd-wrt", "fritz!box", "edgeos", "edgerouter", "asuswrt", "freshtomato"}, //nolint:misspell
		weights{Router: 50}},
	{[]string{"router"}, weights{Router: 40}},
	// UniFi OS runs on UniFi gateways, but also on Cloud Keys and NVRs.
	{[]string{"unifi os"}, weights{Router: 25}},
	// Firewalls.
	{[]string{"pfsense", "opnsense", "fortigate", "sonicwall"}, weights{Firewall: 55}},
	// Switches and access points.
	// A bare "switch" also names smart plugs and relays ("Smart Switch"), so
	// it needs a second signal; ProSAFE is Netgear's managed switch line.
	{[]string{"prosafe"}, weights{Switch: 40}},
	{[]string{"switch"}, weights{Switch: 30}},
	{[]string{"access point", "airos"}, weights{AccessPoint: 45}},
	// NAS.
	{[]string{"synology", "diskstation", "qnap", "qts", "truenas", "freenas", "openmediavault", "unraid",
		"readynas", "asustor", "terramaster"}, weights{NAS: 55}},
	// Hypervisors.
	{[]string{"proxmox virtual environment", "esxi", "xcp-ng"}, weights{Hypervisor: 60}},
	// Printers: HP, Ricoh, Samsung, Toshiba, Kyocera, Canon and Brother web UIs.
	{[]string{"laserjet", "officejet", "deskjet", "jetdirect", "web image monitor", "syncthru", "topaccess",
		"command center rx"}, weights{Printer: 55}},
	{[]string{"printer", "remote ui", "brother"}, weights{Printer: 45}},
	// HP's printer UI calls itself the Embedded Web Server, but so do other
	// devices' UIs: a hint only.
	{[]string{"embedded web server"}, weights{Printer: 30}},
	// Cameras. "NETSurveillance" is the Xiongmai DVR/camera web UI.
	{[]string{"ip camera", "network camera", "netsurveillance", "hikvision", "dahua", "reolink", "amcrest",
		"foscam"}, weights{Camera: 55}},
	{[]string{"camera", "webcam"}, weights{Camera: 40}},
	// NVR and DVR software also runs on servers and NAS: a hint only.
	{[]string{"nvr", "dvr"}, weights{Camera: 30}},
	// Smart home.
	{[]string{"home assistant", "shelly", "tasmota", "philips hue", "deconz", "phoscon"}, weights{SmartHome: 55}},
	{[]string{"esphome", "openhab", "homey", "zigbee2mqtt", "homebridge"}, weights{SmartHome: 50}},
	// Climate. Mill panel heaters serve their local API page on port 80.
	{[]string{"mill", "adax", "nibe", "daikin", "melcloud", "netatmo", "flexit"}, weights{Climate: 45}},
	// Energy. Venus OS is the Victron GX device's UI.
	{[]string{"easee", "zaptec", "tibber", "fronius", "solaredge", "victron", "venus os", "enphase",
		"sunny boy", "sunny webbox", "openwb", "go-echarger", "wallbox"}, weights{Energy: 50}},
	// Envoy is Enphase's gateway, but also the Envoy proxy's admin page.
	{[]string{"envoy"}, weights{Energy: 30}},
	// Appliances. Valetudo is open firmware for robot vacuums.
	{[]string{"miele", "home connect"}, weights{Appliance: 45}},
	{[]string{"roborock", "valetudo"}, weights{Appliance: 50}},
	// TV and media. The Devialet Phantom's page is "Devialet Configuration".
	{[]string{"devialet", "sonos", "roku", "chromecast", "bravia", "webos", "kodi", "volumio", "moode",
		"squeezebox", "lyrion", "denon", "marantz"}, weights{TVMedia: 50}},
	// VoIP.
	{[]string{"grandstream", "yealink", "polycom", "fanvil", "snom", "gigaset", "cisco ip phone"},
		weights{VoIP: 55}},
	{[]string{"freepbx", "asterisk", "3cx"}, weights{VoIP: 45}},
	// UPS management cards.
	{[]string{"network management card", "powerchute"}, weights{IoT: 45}},
	// Server software with a web UI of its own.
	{[]string{"iis windows server"}, weights{Server: 40}},
	{[]string{"pi-hole", "adguard home", "portainer", "cockpit", "webmin", "grafana", "nextcloud", "gitlab",
		"jenkins"}, weights{Server: 35}},
}

// osFamilyRules match the normalized os_family (lower-cased, see
// internal/osfamily). Families are coarse, so only iOS, which nmap reports
// for iPhones and iPads alike, scores here; the OS name tells iPadOS apart
// through textRules. Cisco IOS is normalized to Embedded, but rows stored
// before normalization may still say "IOS", hence the guard in scoreOS.
var osFamilyRules = map[string]weights{
	"ios": {Phone: 30, Tablet: 15},
}

// osClassRules match the nmap osclass type of the best OS match
// (lower-cased). They are part of the OS guess, so osWeight discounts them
// like the OS name. Types spelled like a device type reuse its constant.
var osClassRules = map[string]weights{
	string(Router):     {Router: 30},
	"broadband router": {Router: 30},
	string(Switch):     {Switch: 30},
	"wap":              {AccessPoint: 30},
	string(Firewall):   {Firewall: 30},
	string(Printer):    {Printer: 30},
	"print server":     {Printer: 25},
	"webcam":           {Camera: 30},
	"media device":     {TVMedia: 30},
	"game console":     {GameConsole: 30},
	string(Phone):      {Phone: 30},
	"voip phone":       {VoIP: 30},
	"voip adapter":     {VoIP: 30},
	"pbx":              {VoIP: 25},
	"storage-misc":     {NAS: 30},
	"power-device":     {IoT: 20},
}

// portRules match an open port, keyed "port/protocol".
var portRules = map[string]weights{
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

// categoryRules match the port_definitions.category of open ports. Each
// distinct category counts once per host. Categories are normalised to
// lower-case with '-' and ' ' replaced by '_'; unknown categories are
// ignored, so new catalog categories cost nothing until a rule names them.
var categoryRules = map[string]weights{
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
	"printer":         {Printer: 25},
	"print":           {Printer: 25},
	"camera":          {Camera: 25},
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

// mdnsRules match DNS-SD service types a host advertises over mDNS, in
// normalised form ("_ipp._tcp").
var mdnsRules = map[string]weights{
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

// oidRule matches an SNMP sysObjectID under an enterprise OID prefix. Only
// the longest matching prefix applies, so a product-line prefix (HP
// printers, 1.3.6.1.4.1.11.2.3.9) overrides its vendor prefix (HP, .11).
type oidRule struct {
	prefix string
	add    weights
}

var oidRules = []oidRule{
	{"1.3.6.1.4.1.9", weights{Router: 25, Switch: 25}},        // Cisco
	{"1.3.6.1.4.1.14988", weights{Router: 55}},                // MikroTik
	{"1.3.6.1.4.1.2636", weights{Router: 45}},                 // Juniper
	{"1.3.6.1.4.1.41112", weights{AccessPoint: 40}},           // Ubiquiti
	{"1.3.6.1.4.1.14823", weights{AccessPoint: 45}},           // Aruba
	{"1.3.6.1.4.1.25053", weights{AccessPoint: 50}},           // Ruckus
	{"1.3.6.1.4.1.29671", weights{AccessPoint: 40}},           // Meraki
	{"1.3.6.1.4.1.4413", weights{Switch: 40}},                 // Broadcom FASTPATH (EdgeSwitch, ...)
	{"1.3.6.1.4.1.4526", weights{Switch: 30}},                 // Netgear
	{"1.3.6.1.4.1.11863", weights{Switch: 25, Router: 15}},    // TP-Link
	{"1.3.6.1.4.1.890", weights{Switch: 25, Router: 20}},      // Zyxel
	{"1.3.6.1.4.1.12356", weights{Firewall: 60}},              // Fortinet
	{"1.3.6.1.4.1.25461", weights{Firewall: 60}},              // Palo Alto
	{"1.3.6.1.4.1.8741", weights{Firewall: 60}},               // SonicWall
	{"1.3.6.1.4.1.12325", weights{Firewall: 40}},              // pfSense / bsnmpd
	{"1.3.6.1.4.1.6574", weights{NAS: 60}},                    // Synology
	{"1.3.6.1.4.1.24681", weights{NAS: 60}},                   // QNAP
	{"1.3.6.1.4.1.6876", weights{Hypervisor: 55}},             // VMware
	{"1.3.6.1.4.1.11.2.3.9", weights{Printer: 60}},            // HP printers
	{"1.3.6.1.4.1.11", weights{Printer: 15, Switch: 15}},      // HP
	{"1.3.6.1.4.1.2435", weights{Printer: 60}},                // Brother
	{"1.3.6.1.4.1.1602", weights{Printer: 60}},                // Canon
	{"1.3.6.1.4.1.1248", weights{Printer: 60}},                // Epson
	{"1.3.6.1.4.1.253", weights{Printer: 60}},                 // Xerox
	{"1.3.6.1.4.1.367", weights{Printer: 60}},                 // Ricoh
	{"1.3.6.1.4.1.641", weights{Printer: 60}},                 // Lexmark
	{"1.3.6.1.4.1.1347", weights{Printer: 60}},                // Kyocera
	{"1.3.6.1.4.1.39165", weights{Camera: 60}},                // Hikvision
	{"1.3.6.1.4.1.368", weights{Camera: 60}},                  // Axis
	{"1.3.6.1.4.1.318", weights{IoT: 45}},                     // APC (UPS management cards)
	{"1.3.6.1.4.1.311", weights{Workstation: 25, Server: 20}}, // Microsoft
	{"1.3.6.1.4.1.674", weights{Server: 25, Switch: 10}},      // Dell
	{"1.3.6.1.4.1.8072", weights{Server: 10}},                 // Net-SNMP (Linux/BSD)
}

// patternRule matches a case-insensitive regular expression.
type patternRule struct {
	pattern string
	add     weights
}

// Apple uses the same MacNN,N family for notebooks and desktops. Only
// exact identifiers tell us the form factor. Keys are case folded.
var macModels = map[string]Type{
	"mac13,1": Workstation, "mac13,2": Workstation,

	"mac14,2": Laptop, "mac14,5": Laptop, "mac14,6": Laptop, "mac14,7": Laptop,
	"mac14,9": Laptop, "mac14,10": Laptop, "mac14,15": Laptop,
	"mac14,3": Workstation, "mac14,8": Workstation, "mac14,12": Workstation,
	"mac14,13": Workstation, "mac14,14": Workstation,

	"mac15,3": Laptop, "mac15,6": Laptop, "mac15,7": Laptop, "mac15,8": Laptop,
	"mac15,9": Laptop, "mac15,10": Laptop, "mac15,11": Laptop, "mac15,12": Laptop, "mac15,13": Laptop,
	"mac15,4": Workstation, "mac15,5": Workstation, "mac15,14": Workstation,

	"mac16,1": Laptop, "mac16,5": Laptop, "mac16,6": Laptop, "mac16,7": Laptop,
	"mac16,8": Laptop, "mac16,12": Laptop, "mac16,13": Laptop,
	"mac16,2": Workstation, "mac16,3": Workstation, "mac16,9": Workstation,
	"mac16,10": Workstation, "mac16,11": Workstation,
}

// Model identifiers are stronger than generic OS guesses or AirPlay services.
var mdnsModelRules = []patternRule{
	{`^MacBook`, weights{Laptop: 90}},
	{`^(?:iMac|Macmini|MacPro)[0-9]+,`, weights{Workstation: 90}},
	// An unlisted Mac gives both types a hint below Threshold. A MacBook
	// hostname or other evidence can still decide the form factor.
	{`^Mac[0-9]+,[0-9]+$`, weights{Workstation: 25, Laptop: 20}},
	{`^(?:AppleTV|AudioAccessory)[0-9]+,`, weights{TVMedia: 90}},
	{`^iPhone[0-9]+,`, weights{Phone: 90}},
	{`^iPad[0-9]+,`, weights{Tablet: 90}},
	{`^Watch[0-9]+,`, weights{IoT: 90}},
}

// b is the left boundary shared by hostname patterns: start of name or a
// non-letter. e is the right boundary: end of name or a non-letter (digits
// count, so "cam01" and "ds920" match).
const (
	b = `(?:^|[^a-z])`
	e = `(?:[^a-z]|$)`
)

var hostnameRules = []patternRule{
	{`iphone`, weights{Phone: 55}},
	{`ipad`, weights{Tablet: 55}},
	{`macbook`, weights{Laptop: 55}},
	{b + `(?:imac|mac-?mini|mac-?pro|mac-?studio)` + e, weights{Workstation: 45}},
	// macOS's default name for a Mac it cannot name by model: "Mac",
	// "Annas-Mac", "Mac-2" for a duplicate. Only at the end of the name, so
	// names built from a MAC address ("mac-0a1b2c") and free text ("MAC
	// filter AP") do not count, and a Mac mini scores once, above.
	{b + `mac(?:-\d+)?$`, weights{Workstation: 45}},
	{b + `laptop`, weights{Laptop: 50}},
	{`thinkpad|` + b + `xps` + e + `|surface-?(?:pro|laptop|book)`, weights{Laptop: 40}},
	{b + `(?:desktop|workstation)` + e, weights{Workstation: 45}}, // Windows default: DESKTOP-XXXXXXX
	{b + `pc` + e, weights{Workstation: 35}},
	{b + `(?:android|galaxy|pixel|oneplus|redmi)`, weights{Phone: 40}},
	{b + `(?:brw|npi)[0-9a-f]{6,}`, weights{Printer: 50}},
	{`laserjet|officejet|deskjet|` + b + `(?:printer|epson|canon|mfc)`, weights{Printer: 45}},
	{b + `(?:cam|ipcam|camera|nvr|dvr|doorbell)` + e, weights{Camera: 45}},
	{`diskstation|synology|` + b + `(?:nas|qnap|truenas|freenas)` + e, weights{NAS: 50}},
	{b + `ds[0-9]{3,4}`, weights{NAS: 40}},
	{b + `(?:fw|firewall|pfsense|opnsense|fortigate|sonicwall)` + e, weights{Firewall: 45}},
	{b + `(?:router|gateway|gw|edgerouter|mikrotik|fritz)` + e, weights{Router: 40}},
	// UniFi gateways: the console's default name "unifi", and the UDM, UCG
	// and UXG models. UniFi access points and switches have their own
	// prefixes (UAP, U6, USW).
	{`^unifi$|` + b + `(?:udm|ucg|uxg)` + e, weights{Router: 45}},
	{b + `(?:ap|uap|wap|access-?point)` + e, weights{AccessPoint: 35}},
	// "switch" and Ubiquiti's "usw" prefix (USW-Flex-2, Switch24PoE) say
	// more than the "sw" abbreviation.
	{b + `(?:switch|usw)` + e, weights{Switch: 45}},
	{b + `sw` + e, weights{Switch: 35}},
	{b + `(?:esxi?|pve|proxmox|hyper-?v|xenserver|xcp-ng)` + e, weights{Hypervisor: 45}},
	{b + `(?:srv|server|db|sql|web|www|mail|smtp|ns|dc|ldap|k8s|kube|docker)` + e, weights{Server: 30}},
	{`playstation|nintendo|steamdeck|xbox|` + b + `(?:ps4|ps5)` + e, weights{GameConsole: 55}},
	{`chromecast|appletv|apple-tv|firetv|fire-tv|lgwebos|bravia|` +
		b + `(?:roku|shield|sonos|webos|tv|plex|kodi|htpc|roon)` + e, weights{TVMedia: 45}},
	// AV receivers: Denon-AVC-X4800H, Marantz-SR8015, AVR-X3700H.
	{b + `(?:denon|marantz|avc|avr)` + e, weights{TVMedia: 45}},
	// Devialet speakers name themselves Phantom108dB-<serial>, Phantom-...
	// or Devialet-....
	{b + `(?:devialet|phantom)` + e, weights{TVMedia: 50}},
	{`homeassistant|home-assistant|google-?home|shelly|tasmota|esphome|smartthings|` +
		b + `(?:echo|alexa|nest|hue|hass|tuya|sonoff|wemo|homey)` + e, weights{SmartHome: 45}},
	// Appliances. Home Connect devices are named <BRAND>-<model>-<hex>
	// ("GAGGENAU-RB472305-68A40E8C1865") and Miele devices Miele-<id>. Brand
	// names are defaults at 45; the kind of appliance scores more.
	{`^(?:bosch|siemens|gaggenau|neff|thermador|miele|electrolux|aeg|whirlpool)-|` +
		b + `(?:miele|gaggenau|thermador|electrolux|whirlpool)` + e, weights{Appliance: 45}},
	{b + `(?:dish-?washer|washer|washing-?machine|dryer|tumble-?dryer|oven|fridge|refrigerator|freezer|` +
		`vacuum|roborock|roomba|irobot|ecovacs|deebot|dreame)` + e, weights{Appliance: 50}},
	// Climate.
	{b + `(?:heater|heat-?pump|thermostat|air-?con|mill|adax|glamox|nibe|daikin|melcloud|panasonic-ac|tado|` +
		`netatmo|ecobee|flexit)` + e, weights{Climate: 45}},
	// Energy. The Tibber Pulse names itself Pulse<MAC>.
	{b + `(?:easee|zaptec|wallbox|tibber|fronius|sma|solaredge|victron|powerwall|envoy|inverter|charger|` +
		`ev-?charger)` + e + `|^pulse[0-9a-f]{6,}$`, weights{Energy: 45}},
	// "espressif" is the default DHCP hostname of ESP-IDF firmware.
	{b + `espressif` + e, weights{IoT: 45}},
	{b + `(?:esp|iot|sensor|zigbee|mqtt)` + e, weights{IoT: 35}},
	{b + `(?:voip|sip|polycom|yealink|grandstream|snom|phone)` + e, weights{VoIP: 40}},
}
