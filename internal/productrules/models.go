package productrules

// PatternRule matches a case-insensitive regular expression.
type PatternRule struct {
	Pattern string
	Add     Weights
}

// Apple uses the same MacNN,N family for notebooks and desktops. Only
// exact identifiers tell us the form factor. Keys are case folded.
func macModels() map[string]Type {
	return map[string]Type{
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
}

// Model identifiers are stronger than generic OS guesses or AirPlay services.
// Patterns match the whole identifier, so a longer string is no model.
func mdnsModelRules() []PatternRule {
	return []PatternRule{
		{`^MacBook(?:Air|Pro)?(?:[0-9]+,[0-9]+)?$`, Weights{Laptop: 90}},
		{`^(?:iMac|Macmini|MacPro)[0-9]+,[0-9]+$`, Weights{Workstation: 90}},
		// An unlisted Mac gives both types a hint below Threshold. A MacBook
		// hostname or other evidence can still decide the form factor.
		{`^Mac[0-9]+,[0-9]+$`, Weights{Workstation: 25, Laptop: 20}},
		{`^(?:AppleTV|AudioAccessory)[0-9]+,[0-9]+$`, Weights{TVMedia: 90}},
		{`^iPhone[0-9]+,[0-9]+$`, Weights{Phone: 90}},
		{`^iPad[0-9]+,[0-9]+$`, Weights{Tablet: 90}},
		{`^Watch[0-9]+,[0-9]+$`, Weights{IoT: 90}},
	}
}

// b is the left boundary shared by hostname patterns: start of name or a
// non-letter. e is the right boundary: end of name or a non-letter (digits
// count, so "cam01" and "ds920" match).
const (
	b = `(?:^|[^a-z])`
	e = `(?:[^a-z]|$)`
)

func hostnameRules() []PatternRule {
	return []PatternRule{
		{`iphone`, Weights{Phone: 55}},
		{`ipad`, Weights{Tablet: 55}},
		// "MBP" and "MBA" are short for MacBook Pro and Air. They must be a word
		// of their own, with at most a screen size or number after them
		// ("MBP16"), so a serial number such as "7MBP3K2" does not count.
		{`macbook|(?:^|[^\pL\pN])(?:mbp|mba)[0-9]{0,2}(?:[^\pL\pN]|$)`, Weights{Laptop: 55}},
		{b + `(?:imac|mac-?mini|mac-?pro|mac-?studio)` + e, Weights{Workstation: 45}},
		// macOS's default name for a Mac it cannot name by model: "Mac",
		// "Annas-Mac", "Mac-2" for a duplicate. Only at the end of the name, so
		// names built from a MAC address ("mac-0a1b2c") and free text ("MAC
		// filter AP") do not count, and a Mac mini scores once, above.
		{b + `mac(?:-\d+)?$`, Weights{Workstation: 45}},
		{b + `laptop`, Weights{Laptop: 50}},
		{`thinkpad|` + b + `xps` + e + `|surface-?(?:pro|laptop|book)`, Weights{Laptop: 40}},
		{b + `(?:desktop|workstation)` + e, Weights{Workstation: 45}}, // Windows default: DESKTOP-XXXXXXX
		{b + `pc` + e, Weights{Workstation: 35}},
		{b + `(?:android|galaxy|pixel|oneplus|redmi)`, Weights{Phone: 40}},
		{b + `(?:brw|npi)[0-9a-f]{6,}`, Weights{Printer: 50}},
		{`laserjet|officejet|deskjet|` + b + `(?:printer|epson|canon|mfc)`, Weights{Printer: 45}},
		{b + `(?:cam|ipcam|camera|nvr|dvr|doorbell)` + e, Weights{Camera: 45}},
		{`diskstation|synology|` + b + `(?:nas|qnap|truenas|freenas)` + e, Weights{NAS: 50}},
		{b + `ds[0-9]{3,4}`, Weights{NAS: 40}},
		{b + `(?:fw|firewall|pfsense|opnsense|fortigate|sonicwall)` + e, Weights{Firewall: 45}},
		{b + `(?:router|edgerouter|mikrotik|fritz)` + e, Weights{Router: 40}},
		// Smart-home hubs call themselves a gateway too ("gw-D8E7"), so this
		// stays below Threshold: a router needs 15 more points, such as DHCP,
		// both DNS ports or a router OS match.
		{b + `(?:gateway|gw)` + e, Weights{Router: 25}},
		// UniFi gateways: the console's default name "unifi", and the UDM, UCG
		// and UXG models. UniFi access points and switches have their own
		// prefixes (UAP, U6, USW).
		{`^unifi$|` + b + `(?:udm|ucg|uxg)` + e, Weights{Router: 45}},
		{b + `(?:ap|uap|wap|access-?point)` + e, Weights{AccessPoint: 35}},
		// "switch" and Ubiquiti's "usw" prefix (USW-Flex-2, Switch24PoE) say
		// more than the "sw" abbreviation.
		{b + `(?:switch|usw)` + e, Weights{Switch: 45}},
		{b + `sw` + e, Weights{Switch: 35}},
		{b + `(?:esxi?|pve|proxmox|hyper-?v|xenserver|xcp-ng)` + e, Weights{Hypervisor: 45}},
		{b + `(?:srv|server|db|sql|web|www|mail|smtp|ns|dc|ldap|k8s|kube|docker)` + e, Weights{Server: 30}},
		{`playstation|nintendo|steamdeck|xbox|` + b + `(?:ps4|ps5)` + e, Weights{GameConsole: 55}},
		{`chromecast|appletv|apple-tv|firetv|fire-tv|lgwebos|bravia|` +
			b + `(?:roku|shield|sonos|webos|tv|plex|kodi|htpc|roon)` + e, Weights{TVMedia: 45}},
		// AV receivers: Denon-AVC-X4800H, Marantz-SR8015, AVR-X3700H.
		{b + `(?:denon|marantz|avc|avr)` + e, Weights{TVMedia: 45}},
		// Devialet speakers name themselves Phantom108dB-<serial>, Phantom-...
		// or Devialet-....
		{b + `(?:devialet|phantom)` + e, Weights{TVMedia: 50}},
		// "Plejd-Gateway" is the default name of Plejd's lighting gateway.
		{`homeassistant|home-assistant|google-?home|shelly|tasmota|esphome|smartthings|` +
			b + `(?:echo|alexa|nest|hue|hass|tuya|sonoff|wemo|homey|plejd)` + e, Weights{SmartHome: 45}},
		// Appliances. Home Connect devices are named <BRAND>-<model>-<hex>
		// ("GAGGENAU-RB472305-68A40E8C1865") and Miele devices Miele-<id>. Brand
		// names are defaults at 45; the kind of appliance scores more.
		{`^(?:bosch|siemens|gaggenau|neff|thermador|miele|electrolux|aeg|whirlpool)-|` +
			b + `(?:miele|gaggenau|thermador|electrolux|whirlpool)` + e, Weights{Appliance: 45}},
		{b + `(?:dish-?washer|washer|washing-?machine|dryer|tumble-?dryer|oven|fridge|refrigerator|freezer|` +
			`vacuum|roborock|roomba|irobot|ecovacs|deebot|dreame)` + e, Weights{Appliance: 50}},
		// Climate.
		{b + `(?:heater|heat-?pump|thermostat|air-?con|mill|adax|glamox|nibe|daikin|melcloud|panasonic-ac|tado|` +
			`netatmo|ecobee|flexit)` + e, Weights{Climate: 45}},
		// Energy. The Tibber Pulse names itself Pulse<MAC>.
		{b + `(?:easee|zaptec|wallbox|tibber|fronius|sma|solaredge|victron|powerwall|envoy|inverter|charger|` +
			`ev-?charger)` + e + `|^pulse[0-9a-f]{6,}$`, Weights{Energy: 45}},
		// "espressif" is the default DHCP hostname of ESP-IDF firmware.
		{b + `espressif` + e, Weights{IoT: 45}},
		{b + `(?:esp|iot|sensor|zigbee|mqtt)` + e, Weights{IoT: 35}},
		{b + `(?:voip|sip|polycom|yealink|grandstream|snom|phone)` + e, Weights{VoIP: 40}},
	}
}
