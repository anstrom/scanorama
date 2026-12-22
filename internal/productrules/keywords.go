package productrules

const webcam = "webcam"

// KeywordRule fires when any of its keywords occurs in the signal text as a
// whole word (case-insensitive).
type KeywordRule struct {
	Keywords []string
	Add      Weights
}

// vendorRules match the MAC OUI vendor name (e.g. "Hangzhou Hikvision Digital
// Technology Co.,Ltd.").
//
//nolint:goconst // keyword tables repeat brand names on purpose
func vendorRules() []KeywordRule {
	return []KeywordRule{
		// Cameras.
		{[]string{"hikvision", "dahua", "axis communications", "reolink", "foscam", "vivotek", "mobotix"},
			Weights{Camera: 50}},
		{[]string{"hanwha", "amcrest", "uniview", "wyze"}, Weights{Camera: 45}},
		// Printers.
		{[]string{"lexmark", "xerox", "kyocera"}, Weights{Printer: 50}},
		{[]string{"brother", "ricoh", "konica minolta", "zebra technologies"}, Weights{Printer: 45}},
		{[]string{"seiko epson", "epson"}, Weights{Printer: 40}},
		{[]string{"canon"}, Weights{Printer: 35}},
		{[]string{"hp inc", "hewlett packard", "hewlett-packard"}, Weights{Printer: 20, Workstation: 10, Server: 10}},
		// NAS.
		{[]string{"synology", "qnap", "asustor"}, Weights{NAS: 50}},
		{[]string{"terramaster", "drobo"}, Weights{NAS: 45}},
		{[]string{"buffalo"}, Weights{NAS: 25, Router: 10}},
		{[]string{"western digital"}, Weights{NAS: 20}},
		// Routers and gateways.
		{[]string{"mikrotik", "routerboard", "draytek", "avm audiovisuelles"}, Weights{Router: 45}},
		{[]string{"arris", "technicolor", "sagemcom"}, Weights{Router: 35}},
		{[]string{"juniper"}, Weights{Router: 30, Switch: 10}},
		{[]string{"netgear", "zyxel"}, Weights{Router: 25, Switch: 10}},
		{[]string{"tp-link"}, Weights{Router: 20, AccessPoint: 10, SmartHome: 10}},
		{[]string{"cisco"}, Weights{Router: 20, Switch: 20}},
		{[]string{"asustek"}, Weights{Router: 10, Workstation: 15}},
		// Access points.
		{[]string{"ruckus"}, Weights{AccessPoint: 45}},
		{[]string{"aruba", "cambium"}, Weights{AccessPoint: 40}},
		{[]string{"meraki", "eero"}, Weights{AccessPoint: 35, Router: 15}},
		{[]string{"ubiquiti"}, Weights{AccessPoint: 30, Router: 15, Switch: 10}},
		// Firewalls.
		{[]string{"fortinet", "palo alto", "sonicwall", "watchguard", "netgate"}, Weights{Firewall: 50}},
		{[]string{"check point", "sophos"}, Weights{Firewall: 40}},
		// Virtual NICs: the host is a VM guest, which is a server more often than not.
		// devicetype.scoreVMGuest adds to these when other signals agree.
		{[]string{"vmware", "proxmox server solutions"}, Weights{Server: 25}},
		{[]string{"xensource"}, Weights{Server: 20}},
		{[]string{"parallels"}, Weights{Workstation: 15}},
		// Servers and PCs.
		{[]string{"super micro", "supermicro"}, Weights{Server: 35}},
		{[]string{"dell"}, Weights{Workstation: 15, Server: 10}},
		{[]string{"lenovo"}, Weights{Workstation: 20, Laptop: 10}},
		{[]string{"intel corporate"}, Weights{Workstation: 15, Laptop: 10}},
		// Phones and tablets.
		{[]string{"oneplus", "oppo", "vivo mobile", "motorola mobility"}, Weights{Phone: 40}},
		{[]string{"htc"}, Weights{Phone: 30}},
		{[]string{"xiaomi"}, Weights{Phone: 25, SmartHome: 15}},
		{[]string{"samsung electronics"}, Weights{Phone: 20, TVMedia: 15, Tablet: 10}},
		{[]string{"huawei"}, Weights{Phone: 15, Router: 15}},
		{[]string{"apple"}, Weights{Phone: 15, Tablet: 10, Workstation: 10, Laptop: 10}},
		{[]string{"google"}, Weights{Phone: 15, TVMedia: 15, SmartHome: 15}},
		// TV and media.
		{[]string{"sonos", "roku"}, Weights{TVMedia: 55}},
		{[]string{"vizio"}, Weights{TVMedia: 50}},
		{[]string{"bose"}, Weights{TVMedia: 45}},
		{[]string{"devialet"}, Weights{TVMedia: 50}},
		{[]string{"hisense", "denon", "sound united"}, Weights{TVMedia: 40}},
		{[]string{"lg electronics", "tcl"}, Weights{TVMedia: 30}},
		{[]string{"yamaha"}, Weights{TVMedia: 25}},
		{[]string{"nvidia"}, Weights{TVMedia: 20, Workstation: 10}},
		// Game consoles.
		{[]string{"nintendo", "sony interactive"}, Weights{GameConsole: 55}},
		{[]string{"valve"}, Weights{GameConsole: 40}},
		// Appliances. BSH (Bosch, Siemens, Gaggenau, Neff, Thermador) and Miele
		// are brand defaults: 45 clears Threshold alone, but a product-specific
		// rule or a distinctive port outweighs it. Bare "bosch" and "siemens"
		// are left out: Bosch Security Systems makes cameras and Siemens makes
		// industrial controllers.
		{[]string{"bsh hausgeräte", "bsh hausgeraete", "bsh home appliances", "miele"}, Weights{Appliance: 45}},
		{[]string{"electrolux", "whirlpool", "irobot", "roborock", "ecovacs", "dreame"}, Weights{Appliance: 45}},
		// Climate.
		{[]string{"mill international", "adax", "glamox", "nibe", "daikin", "tado", "netatmo", "ecobee"},
			Weights{Climate: 45}},
		{[]string{"mitsubishi electric"}, Weights{Climate: 30}},
		// Energy.
		{[]string{"easee", "zaptec", "fronius", "sma solar", "solaredge", "victron", "enphase"}, Weights{Energy: 50}},
		{[]string{"tesla"}, Weights{Energy: 35}},
		// Smart home.
		{[]string{"signify", "philips lighting", "lifx", "nest labs", "allterco", "shelly", "athom"},
			Weights{SmartHome: 50}},
		{[]string{"tuya", "itead", "lumi united", "aqara"}, Weights{SmartHome: 45}},
		{[]string{"ikea"}, Weights{SmartHome: 40}},
		{[]string{"belkin"}, Weights{SmartHome: 25, Router: 10}},
		{[]string{"amazon technologies"}, Weights{SmartHome: 25, TVMedia: 20}},
		// Generic IoT.
		{[]string{"espressif"}, Weights{IoT: 40, SmartHome: 10}},
		{[]string{"american power conversion", "schneider electric"}, Weights{IoT: 35}},
		{[]string{"texas instruments", "silicon labs", "silicon laboratories"}, Weights{IoT: 25}},
		{[]string{"murata"}, Weights{IoT: 20}},
		{[]string{"raspberry pi"}, Weights{IoT: 20, Server: 15}},
		// VoIP.
		{[]string{"polycom", "yealink", "grandstream", "snom"}, Weights{VoIP: 55}},
		{[]string{"fanvil"}, Weights{VoIP: 50}},
		{[]string{"avaya", "mitel", "gigaset"}, Weights{VoIP: 45}},
	}
}

// textRules match free text describing the host: nmap OS family and name,
// SNMP sysDescr and service banners.
func textRules() []KeywordRule {
	return []KeywordRule{
		// Routers.
		// MikroTik RouterOS, not a misspelling of "routers".
		{[]string{"routeros", "openwrt", "dd-wrt", "edgerouter", "fritz!os", "fritz!box"}, //nolint:misspell
			Weights{Router: 50}},
		{[]string{"mikrotik", "edgeos", "vyos"}, Weights{Router: 45}},
		{[]string{"junos"}, Weights{Router: 40}},
		{[]string{"cisco ios"}, Weights{Router: 30, Switch: 25}},
		{[]string{"dropbear"}, Weights{Router: 10, IoT: 10}},
		// Switches.
		{[]string{"catalyst", "procurve"}, Weights{Switch: 50}},
		{[]string{"extremexos", "comware"}, Weights{Switch: 45}},
		{[]string{"switch", "nexus"}, Weights{Switch: 35}},
		// Access points.
		{[]string{"aironet"}, Weights{AccessPoint: 50}},
		{[]string{"access point", "wireless ap", "unifi ap"}, Weights{AccessPoint: 45}},
		{[]string{"airos", "unifi"}, Weights{AccessPoint: 30}},
		// Firewalls.
		{[]string{"fortigate", "fortios", "pan-os", "pfsense", "opnsense", "sonicwall"}, Weights{Firewall: 60}},
		{[]string{"cisco asa", "cisco adaptive security", "watchguard"}, Weights{Firewall: 55}},
		{[]string{"palo alto"}, Weights{Firewall: 50}},
		{[]string{"check point", "checkpoint", "sophos"}, Weights{Firewall: 40}},
		// Hypervisors.
		{[]string{"esxi", "vmware esx", "vmware authentication daemon"}, Weights{Hypervisor: 60}},
		{[]string{"proxmox", "pve-manager", "pve-api-daemon"}, Weights{Hypervisor: 55}},
		{[]string{"xenserver", "xcp-ng", "citrix hypervisor"}, Weights{Hypervisor: 50}},
		{[]string{"hyper-v", "oracle vm server"}, Weights{Hypervisor: 45}},
		// NAS.
		{[]string{"synology", "diskstation", "qnap", "truenas", "freenas", "readynas", "asustor", "terramaster"},
			Weights{NAS: 55}},
		{[]string{"unraid", "openmediavault"}, Weights{NAS: 50}},
		{[]string{"samba"}, Weights{NAS: 10, Server: 10}},
		// Printers.
		{[]string{"laserjet", "officejet", "jetdirect", "bizhub", "imagerunner"}, Weights{Printer: 60}},
		{[]string{"deskjet", "pagewide"}, Weights{Printer: 55}},
		{[]string{"kyocera", "lexmark", "xerox"}, Weights{Printer: 50}},
		{[]string{"printer", "ricoh", "konica minolta"}, Weights{Printer: 45}},
		{[]string{"epson"}, Weights{Printer: 35}},
		{[]string{"brother"}, Weights{Printer: 30}},
		{[]string{"cups"}, Weights{Printer: 20}},
		// Cameras.
		{[]string{"hikvision", "ip camera", "network camera"}, Weights{Camera: 55}},
		{[]string{"dahua", "dnvrs-webs", "reolink", "amcrest", "foscam"}, Weights{Camera: 50}},
		{[]string{webcam, "app-webs"}, Weights{Camera: 45}},
		{[]string{"camera"}, Weights{Camera: 40}},
		{[]string{"nvr", "dvr"}, Weights{Camera: 30}},
		{[]string{"goahead"}, Weights{Camera: 15, IoT: 15}},
		// Phones and tablets.
		{[]string{"iphone"}, Weights{Phone: 55}},
		{[]string{"ipad", "ipados"}, Weights{Tablet: 55}},
		// There is no wearable type; a watch is a personal mobile device.
		{[]string{"watchos", "apple watch"}, Weights{Phone: 45}},
		{[]string{"android"}, Weights{Phone: 35, Tablet: 10}},
		// TV and media.
		{[]string{"apple tv", "tvos", "chromecast", "android tv", "google tv", "sonos"}, Weights{TVMedia: 55}},
		{[]string{"roku", "bravia", "fire tv", "firetv"}, Weights{TVMedia: 50}},
		{[]string{"webos"}, Weights{TVMedia: 40}},
		{[]string{"tizen", "kodi", "roonserver", "roon labs"}, Weights{TVMedia: 35}},
		// Game consoles.
		{[]string{"playstation", "xbox", "nintendo"}, Weights{GameConsole: 60}},
		{[]string{"steamos"}, Weights{GameConsole: 40}},
		// Smart home.
		{[]string{"philips hue", "hue bridge", "shelly", "tasmota"}, Weights{SmartHome: 55}},
		{[]string{"home assistant", "homeassistant", "esphome", "smartthings", "sonoff"}, Weights{SmartHome: 50}},
		{[]string{"openhab", "homey", "tuya"}, Weights{SmartHome: 45}},
		{[]string{"zigbee2mqtt"}, Weights{SmartHome: 40}},
		// Energy.
		{[]string{"fronius", "solaredge", "enphase", "victron", "sunny webbox", "sunny boy"}, Weights{Energy: 50}},
		// IoT.
		{[]string{"esp8266", "esp32"}, Weights{IoT: 50}},
		{[]string{"espressif"}, Weights{IoT: 45}},
		{[]string{"contiki", "network management card"}, Weights{IoT: 40}},
		{[]string{"freertos"}, Weights{IoT: 35}},
		{[]string{"lwip"}, Weights{IoT: 25}},
		{[]string{"embedded"}, Weights{IoT: 15}},
		// VoIP.
		{[]string{"polycom", "yealink", "grandstream", "cisco ip phone"}, Weights{VoIP: 55}},
		{[]string{"snom", "ip phone", "sip phone"}, Weights{VoIP: 50}},
		{[]string{"avaya", "mitel"}, Weights{VoIP: 45}},
		{[]string{"asterisk", "freepbx", "3cx"}, Weights{VoIP: 40}},
		// Servers.
		{[]string{"windows server"}, Weights{Server: 45}},
		{[]string{"microsoft sql server"}, Weights{Server: 25}},
		{[]string{"microsoft-iis"}, Weights{Server: 25}},
		{[]string{"postgresql", "mysql", "mariadb"}, Weights{Server: 15}},
		{[]string{"freebsd", "openbsd", "netbsd", "solaris"}, Weights{Server: 15}},
		{[]string{"linux", "nginx", "apache"}, Weights{Server: 10}},
		// Workstations.
		{[]string{"windows"}, Weights{Workstation: 30}},
		{[]string{"mac os x", "macos", "os x"}, Weights{Workstation: 30, Laptop: 10}},
		{[]string{"darwin"}, Weights{Workstation: 15}},
	}
}

// titleRules match HTTP page titles (the <title> of a device's web UI).
// Appliances that open only port 80 often name the product there, so a
// title is a strong signal; the text rules do not see titles (see
// scoreBannersAndTitles).
func titleRules() []KeywordRule {
	return []KeywordRule{
		// Routers. LuCI/OpenWrt titles are not scored here: they are OpenWrt
		// evidence for scoreOpenWrt, which tells routers from access points.
		// MikroTik's page is "RouterOS router configuration page", not a misspelling.
		{[]string{"routeros", "dd-wrt", "fritz!box", "edgeos", "edgerouter", //nolint:misspell
			"asuswrt", "freshtomato"},
			Weights{Router: 50}},
		{[]string{"router"}, Weights{Router: 40}},
		// UniFi OS runs on UniFi gateways, but also on Cloud Keys and NVRs.
		{[]string{"unifi os"}, Weights{Router: 25}},
		// Firewalls.
		{[]string{"pfsense", "opnsense", "fortigate", "sonicwall"}, Weights{Firewall: 55}},
		// Switches and access points.
		// A bare "switch" also names smart plugs and relays ("Smart Switch"), so
		// it needs a second signal; ProSAFE is Netgear's managed switch line.
		{[]string{"prosafe"}, Weights{Switch: 40}},
		{[]string{"switch"}, Weights{Switch: 30}},
		{[]string{"access point", "airos"}, Weights{AccessPoint: 45}},
		// NAS.
		{[]string{"synology", "diskstation", "qnap", "qts", "truenas", "freenas", "openmediavault", "unraid",
			"readynas", "asustor", "terramaster"}, Weights{NAS: 55}},
		// Hypervisors.
		{[]string{"proxmox virtual environment", "esxi", "xcp-ng"}, Weights{Hypervisor: 60}},
		// Printers: HP, Ricoh, Samsung, Toshiba, Kyocera, Canon and Brother web UIs.
		{[]string{"laserjet", "officejet", "deskjet", "jetdirect", "web image monitor", "syncthru", "topaccess",
			"command center rx"}, Weights{Printer: 55}},
		{[]string{"printer", "remote ui", "brother"}, Weights{Printer: 45}},
		// HP's printer UI calls itself the Embedded Web Server, but so do other
		// devices' UIs: a hint only.
		{[]string{"embedded web server"}, Weights{Printer: 30}},
		// Cameras. "NETSurveillance" is the Xiongmai DVR/camera web UI.
		{[]string{"ip camera", "network camera", "netsurveillance", "hikvision", "dahua", "reolink", "amcrest",
			"foscam"}, Weights{Camera: 55}},
		{[]string{"camera", webcam}, Weights{Camera: 40}},
		// NVR and DVR software also runs on servers and NAS: a hint only.
		{[]string{"nvr", "dvr"}, Weights{Camera: 30}},
		// Smart home.
		{[]string{"home assistant", "shelly", "tasmota", "philips hue", "deconz", "phoscon"}, Weights{SmartHome: 55}},
		{[]string{"esphome", "openhab", "homey", "zigbee2mqtt", "homebridge"}, Weights{SmartHome: 50}},
		// Climate. Mill panel heaters serve their local API page on port 80.
		{[]string{"mill", "adax", "nibe", "daikin", "melcloud", "netatmo", "flexit"}, Weights{Climate: 45}},
		// Energy. Venus OS is the Victron GX device's UI.
		{[]string{"easee", "zaptec", "tibber", "fronius", "solaredge", "victron", "venus os", "enphase",
			"sunny boy", "sunny webbox", "openwb", "go-echarger", "wallbox"}, Weights{Energy: 50}},
		// Envoy is Enphase's gateway, but also the Envoy proxy's admin page.
		{[]string{"envoy"}, Weights{Energy: 30}},
		// Appliances. Valetudo is open firmware for robot vacuums.
		{[]string{"miele", "home connect"}, Weights{Appliance: 45}},
		{[]string{"roborock", "valetudo"}, Weights{Appliance: 50}},
		// TV and media. The Devialet Phantom's page is "Devialet Configuration".
		{[]string{"devialet", "sonos", "roku", "chromecast", "bravia", "webos", "kodi", "volumio", "moode",
			"squeezebox", "lyrion", "denon", "marantz"}, Weights{TVMedia: 50}},
		// VoIP.
		{[]string{"grandstream", "yealink", "polycom", "fanvil", "snom", "gigaset", "cisco ip phone"},
			Weights{VoIP: 55}},
		{[]string{"freepbx", "asterisk", "3cx"}, Weights{VoIP: 45}},
		// UPS management cards.
		{[]string{"network management card", "powerchute"}, Weights{IoT: 45}},
		// Server software with a web UI of its own.
		{[]string{"iis windows server"}, Weights{Server: 40}},
		{[]string{"pi-hole", "adguard home", "portainer", "cockpit", "webmin", "grafana", "nextcloud", "gitlab",
			"jenkins"}, Weights{Server: 35}},
	}
}
