package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Read only descriptive constants. The XML decoder discards patterns,
// examples, responses and all other attributes.
type parameter struct {
	Name  string `xml:"name,attr"`
	Pos   string `xml:"pos,attr"`
	Value string `xml:"value,attr"`
}

type identity struct {
	Kind   productcatalog.Kind
	Vendor string
	Name   string
}

type metadata struct {
	Family string
	Model  string
}

// Only retain an optional label if all nonempty values agree.
func mergeLabel(current, next string) string {
	if current == "" || current == next {
		return next
	}
	if next == "" {
		return current
	}
	return conflict
}

const conflict = "\x00" // Cannot occur in XML.

type metadataIndex map[identity]metadata

func (items metadataIndex) readXML(r io.Reader) error {
	var doc struct {
		XMLName xml.Name `xml:"fingerprints"`
		Records []struct {
			Params []parameter `xml:"param"`
		} `xml:"fingerprint"`
	}
	// #nosec G709 -- bounded archive member, fixed text attributes, no custom entity resolution.
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return err
	}
	for _, record := range doc.Records {
		fields := make(map[string]string)
		for _, p := range record.Params {
			value := strings.TrimSpace(p.Value)
			if p.Pos == "0" && value != "" && !strings.ContainsAny(value, "{}$\\") {
				fields[p.Name] = mergeLabel(fields[p.Name], value)
			}
		}
		items.add(fields, "hw.", productcatalog.Hardware)
		items.add(fields, "os.", productcatalog.OS)
		items.add(fields, "service.", productcatalog.Software)
		items.add(fields, "service.component.", productcatalog.Software)
	}
	return nil
}

func (items metadataIndex) add(fields map[string]string, prefix string, kind productcatalog.Kind) {
	key := identity{kind, fields[prefix+"vendor"], fields[prefix+"product"]}
	if key.Vendor == "" || key.Vendor == conflict || key.Name == "" || key.Name == conflict {
		return
	}
	m := items[key]
	m.Family = mergeLabel(m.Family, fields[prefix+"family"])
	if kind != productcatalog.Software {
		m.Model = mergeLabel(m.Model, fields[prefix+"model"])
	}
	items[key] = m
}

var separators = regexp.MustCompile("[^a-z0-9]+")

func slug(text string) string {
	return strings.Trim(separators.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// These are provisional IDs for review. No generated ID replaces a curated ID.
func (key identity) proposedID() string {
	vendor, name := slug(key.Vendor), slug(key.Name)
	if vendor == "" || name == "" {
		return ""
	}
	if name != vendor && !strings.HasPrefix(name, vendor+"-") {
		name = vendor + "-" + name
	}
	return string(key.Kind) + "-" + name
}

func (items metadataIndex) candidates(revision string) (products []productcatalog.Product, skipped []string) {
	groups := make(map[string][]identity)
	for key := range items {
		id := key.proposedID()
		groups[id] = append(groups[id], key)
	}
	products = make([]productcatalog.Product, 0, len(groups))
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		keys := groups[id]
		if id == "" || len(keys) > 1 {
			for _, key := range keys {
				skipped = append(skipped, fmt.Sprintf("%q: %s %q %q", id, key.Kind, key.Vendor, key.Name))
			}
			continue
		}
		key := keys[0]
		m := items[key]
		p := productcatalog.Product{
			Kind: key.Kind, ID: id, Name: key.Name, Vendor: key.Vendor,
			Source: productcatalog.Source{Provider: "recog", Revision: revision},
		}
		if m.Family != conflict {
			p.Family = m.Family
		}
		if m.Model != conflict {
			p.Model = m.Model
		}
		products = append(products, p)
	}
	slices.Sort(skipped)
	return products, skipped
}
