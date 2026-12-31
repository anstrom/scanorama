package enrichment

import (
	"cmp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// Nmap excludes printer ports. The industrial endpoints also require
// protocol-specific handling and must receive no banner probe payload.
var passiveBannerPortRanges = [...]struct{ first, last int }{
	{9100, 9107}, {102, 102}, {502, 502}, {44818, 44818},
}

func passiveBannerPort(port int) bool {
	for _, ports := range passiveBannerPortRanges {
		if port >= ports.first && port <= ports.last {
			return true
		}
	}
	return false
}

func (p PortInfo) guessed() bool { return p.ServiceMethod == "table" }

func (p PortInfo) tlsService() bool {
	return p.ServiceTLS || (!p.guessed() && strings.EqualFold(p.Service, serviceHTTPS))
}

func (p PortInfo) preferredGrab() bool {
	svc := strings.ToLower(p.Service)
	return !passiveBannerPort(p.Number) && (p.tlsService() || tlsPorts[p.Number] || certificatePorts[p.Number] ||
		httpServices[svc] || svc == serviceSSH || upgradeServices[svc] || (svc != "" && !p.guessed()))
}

func (p PortInfo) withEffectiveService() PortInfo {
	if p.guessed() && !p.preferredGrab() {
		p.Service = ""
	}
	return p
}

func (p PortInfo) needsExtendedProbe() bool {
	svc := strings.ToLower(p.Service)
	return !passiveBannerPort(p.Number) && !tlsPorts[p.Number] && !p.tlsService() &&
		!upgradeServices[svc] && (svc == "" || (p.guessed() &&
		(!certificatePorts[p.Number] || httpServices[svc] || svc == serviceSSH)))
}

type bannerJob struct {
	target  BannerTarget
	port    PortInfo
	pending *pendingBannerGrab
}

// A pending grab carries the original read so its fallback is still attributed
// to the endpoint that began the check, even when it waited for a slot.
type pendingBannerGrab struct {
	target    BannerTarget
	addr      string
	stored    tlsData
	extended  db.ExtendedProbe
	attempted string
	triedHTTP bool // HTTP was also tried after a TLS handshake showed that the port speaks another protocol
	triedSSH  bool
	canProbe  bool
	silent    bool
	keepKnown bool
}

func partitionBannerJobs(jobs []bannerJob) (known, other []*bannerJob) {
	for i := range jobs {
		job := &jobs[i]
		if job.port.preferredGrab() {
			known = append(known, job)
		} else {
			other = append(other, job)
		}
	}
	return known, other
}

type extendedCandidates struct {
	unnamed, guessed []*bannerJob
}

func extendedGroups(jobs []bannerJob) []*extendedCandidates {
	var groups []*extendedCandidates
	byHost := make(map[uuid.UUID]*extendedCandidates)
	for i := range jobs {
		job := &jobs[i]
		job.port.AllowExtendedProbe = false
		if job.pending == nil || !job.pending.canProbe {
			continue
		}
		host := job.target.HostID
		group := byHost[host]
		if group == nil {
			group = &extendedCandidates{}
			byHost[host] = group
			groups = append(groups, group)
		}
		if job.port.Service == "" {
			group.unnamed = append(group.unnamed, job)
		} else {
			group.guessed = append(group.guessed, job)
		}
	}
	return groups
}

// prioritizeExtended alternates unnamed and guessed candidates within a host,
// then takes one candidate per host in each round. Passive work comes last.
func prioritizeExtended(jobs []bannerJob) []*bannerJob {
	groups := extendedGroups(jobs)
	for _, group := range groups {
		slices.SortStableFunc(group.unnamed, compareBannerEndpoints)
		slices.SortStableFunc(group.guessed, compareBannerEndpoints)
	}
	scheduled := make([]*bannerJob, 0, len(jobs))
	for round := range maxExtendedProbesPerHost {
		for _, group := range groups {
			if job := group.take(round); job != nil {
				job.port.AllowExtendedProbe = true
				scheduled = append(scheduled, job)
			}
		}
	}
	for i := range jobs {
		if jobs[i].pending != nil && !jobs[i].port.AllowExtendedProbe && !jobs[i].pending.silent {
			scheduled = append(scheduled, &jobs[i])
		}
	}
	for i := range jobs {
		if jobs[i].pending != nil && jobs[i].pending.silent {
			scheduled = append(scheduled, &jobs[i])
		}
	}
	return scheduled
}

func (g *extendedCandidates) take(round int) *bannerJob {
	first, second := &g.unnamed, &g.guessed
	if round%2 != 0 {
		first, second = second, first
	}
	if len(*first) == 0 {
		first = second
	}
	if len(*first) == 0 {
		return nil
	}
	job := (*first)[0]
	*first = (*first)[1:]
	return job
}

func compareBannerEndpoints(a, b *bannerJob) int {
	if port := cmp.Compare(a.port.Number, b.port.Number); port != 0 {
		return port
	}
	return cmp.Compare(a.target.IP, b.target.IP)
}
