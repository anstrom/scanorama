package evidencerules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// LocalModelTable defines a hardware family and its code-to-model rows.
// FamilyID selects a bundled family in place of Family and Vendor.
type LocalModelTable struct {
	Input        string         `json:"input" validate:"required" enums:"network_name,mdns.device"`
	Pattern      string         `json:"pattern" validate:"required"`
	Family       string         `json:"family,omitempty"`
	Vendor       string         `json:"vendor,omitempty"`
	FamilyID     string         `json:"family_id,omitempty"`
	AdapterBrand string         `json:"adapter_brand,omitempty"`
	Source       string         `json:"source,omitempty"`
	License      string         `json:"license,omitempty"`
	Rows         []ModelCodeRow `json:"rows" validate:"required"`
}

// ModelCodeRow maps one code to a model name. Several rows may name one model.
type ModelCodeRow struct {
	Code  string `json:"code" validate:"required"`
	Model string `json:"model" validate:"required"`
}

// UnmarshalJSON keeps strict field decoding and points structural row errors
// at the same row numbers as semantic validation.
func (d *LocalModelTable) UnmarshalJSON(data []byte) error {
	type fields LocalModelTable
	input := struct {
		*fields
		Rows []json.RawMessage `json:"rows"`
	}{fields: (*fields)(d)}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	if len(input.Rows) > maxTableRows {
		return &RuleValidation{Field: tableRowsField, Message: tableRowLimit}
	}
	d.Rows = make([]ModelCodeRow, len(input.Rows))
	for i, raw := range input.Rows {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&d.Rows[i]); err != nil {
			return &RuleValidation{
				Row: i + 1, Field: tableRowsField, Message: "enter an object with code and model text",
			}
		}
	}
	return nil
}

// RuleValidation identifies a field and, for a table row, its one-based number.
type RuleValidation struct {
	Row     int    `json:"row,omitempty"`
	Field   string `json:"field" validate:"required"`
	Message string `json:"message" validate:"required"`
}

func (e *RuleValidation) Error() string {
	if e.Row != 0 {
		return fmt.Sprintf("row %d: %s", e.Row, e.Message)
	}
	return e.Message
}

const (
	modelNetworkName  = "network_name"
	modelMDNSDevice   = "mdns.device"
	maxTableRows      = 500
	maxTableIDBytes   = 96
	maxModelCodeSize  = 64
	maxTableBytes     = 256 << 10
	maxSourceSize     = 2048
	tableRowsField    = "rows"
	tableCodeField    = "code"
	tablePatternField = "pattern"
	tableSourceField  = "source"
	tableRowLimit     = "enter between 1 and 500 rows"
)

type compiledModelTable struct {
	Table  productcatalog.ModelCodeTable
	Signal Signal
	models []*productcatalog.Product
	rows   []int
}

func (b *bundle) decodeModelTable(entry *LocalRule, source Source) (definition, error) {
	data := entry.ModelTable
	if entry.YAML != "" || entry.Override != nil {
		return definition{}, &RuleValidation{
			Field: "model_table", Message: "leave out yaml and override in a rule with a model list",
		}
	}
	signal, err := data.validate(entry.ID)
	if err != nil {
		return definition{}, err
	}
	encoded, err := json.Marshal(data)
	if err != nil || len(encoded)+len(entry.ID) > maxTableBytes {
		return definition{}, &RuleValidation{
			Field:   "model_table",
			Message: "the list is too large; use fewer rows or shorter names (at most 256 KiB in total)",
		}
	}
	def := definition{id: entry.ID, source: source}
	family, err := b.tableFamily(entry.ID, source, data)
	if err != nil {
		return definition{}, err
	}
	def.productID = family.ID
	if data.FamilyID == "" {
		def.product = family
	}
	models := &compiledModelTable{Signal: signal, Table: productcatalog.ModelCodeTable{
		ID: entry.ID, Fallback: family.ID, Pattern: data.Pattern, AdapterBrand: data.AdapterBrand,
		Source: data.Source, License: data.License, Codes: make(map[string]string, len(data.Rows)),
	}}
	def.table = models
	return def, models.compile(family, data.Rows, source)
}

func (d *LocalModelTable) validate(id string) (Signal, error) {
	var signal Signal
	switch d.Input {
	case modelNetworkName:
		signal = SignalHostname
	case modelMDNSDevice:
		signal = SignalMDNSModel
	default:
		return "", &RuleValidation{Field: "input", Message: "choose where the code is: network_name or mdns.device"}
	}
	switch {
	case len(id) > maxTableIDBytes:
		return "", &RuleValidation{Field: "id", Message: "use a table ID of at most 96 bytes"}
	case len(d.Rows) == 0 || len(d.Rows) > maxTableRows:
		return "", &RuleValidation{Field: tableRowsField, Message: tableRowLimit}
	case d.Pattern == "" || len(d.Pattern) > maxPatternBytes:
		return "", &RuleValidation{Field: tablePatternField, Message: "enter a pattern of at most 256 bytes"}
	case len(d.Source) > maxSourceSize:
		return "", &RuleValidation{Field: tableSourceField, Message: "use a source URL of at most 2,048 bytes"}
	case d.AdapterBrand != "" && !validTableName(d.AdapterBrand):
		return "", &RuleValidation{Field: "adapter_brand", Message: "enter an adapter maker of up to 120 characters"}
	case d.License != "" && !validTableName(d.License):
		return "", &RuleValidation{Field: "license", Message: "enter a license of up to 120 characters"}
	}
	if _, err := compileExpression(d.Pattern); err != nil {
		return "", &RuleValidation{
			Field:   tablePatternField,
			Message: "the pattern has a mistake or repeats a part too often; check its brackets and repeat counts",
		}
	}
	return signal, nil
}

func (b *bundle) tableFamily(id string, source Source, data *LocalModelTable) (*productcatalog.Product, error) {
	if data.FamilyID != "" {
		entry, ok := b.entries[data.FamilyID]
		if !ok || entry.Product.Kind != productcatalog.Hardware || entry.Product.Model != "" ||
			data.Family != "" || data.Vendor != "" {
			return nil, &RuleValidation{
				Field:   "family_id",
				Message: "choose a device family that comes with Scanorama, and leave out family and vendor",
			}
		}
		return &entry.Product, nil
	}
	if !validTableName(data.Family) || !validTableName(data.Vendor) {
		return nil, &RuleValidation{Field: "family", Message: "enter a family and vendor of up to 120 characters each"}
	}
	return &productcatalog.Product{
		ID: id, Kind: productcatalog.Hardware, Name: data.Family, Vendor: data.Vendor,
		Source: productcatalog.Source{Provider: string(source)},
	}, nil
}

func validTableName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= maxModelLength
}

func (t *compiledModelTable) compile(family *productcatalog.Product, rows []ModelCodeRow, source Source) error {
	products := map[string]*productcatalog.Product{family.ID: family}
	rowByCode := make(map[string]int, len(rows))
	// Use the entered model name as the permanent key within this entry.
	// Case variants can share a product, with a deterministic display name.
	for i, row := range rows {
		rowNumber := i + 1
		if err := checkModelRow(row, rowNumber, rowByCode); err != nil {
			return err
		}
		rowByCode[productcatalog.ModelCodeKey(row.Code)] = rowNumber
		const idDigestBytes = 32 // hexadecimal digits
		id := t.Table.ID + "-model-" + digestJSON(strings.ToLower(row.Model))[:idDigestBytes]
		t.Table.Codes[row.Code] = id
		if p := products[id]; p != nil {
			p.Model = min(p.Model, row.Model)
			p.Name = p.Model
			continue
		}
		product := &productcatalog.Product{
			ID: id, Kind: productcatalog.Hardware, Name: row.Model, Model: row.Model, Vendor: family.Vendor,
			Family: family.Name, Relations: productcatalog.Relations{Parent: family.ID},
			Source: productcatalog.Source{Provider: string(source)},
		}
		products[id] = product
		t.models = append(t.models, product)
		t.rows = append(t.rows, rowNumber)
	}
	return t.compileMatcher(products, rowByCode)
}

func checkModelRow(row ModelCodeRow, number int, prior map[string]int) error {
	switch {
	case row.Code == "" || len(row.Code) > maxModelCodeSize:
		return &RuleValidation{Row: number, Field: tableCodeField, Message: "enter a code of up to 64 bytes"}
	case prior[productcatalog.ModelCodeKey(row.Code)] != 0:
		return &RuleValidation{Row: number, Field: tableCodeField, Message: "code already appears in this table"}
	case !validTableName(row.Model):
		return &RuleValidation{Row: number, Field: "model", Message: "enter a model name of up to 120 characters"}
	default:
		return nil
	}
}

func (t *compiledModelTable) compileMatcher(
	products map[string]*productcatalog.Product, rows map[string]int,
) error {
	err := t.Table.CompileLocal(products)
	var code *productcatalog.ModelCodeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &code):
		row := rows[productcatalog.ModelCodeKey(code.Code)]
		return &RuleValidation{Row: row, Field: tableCodeField, Message: code.Message}
	case errors.Is(err, productcatalog.ErrModelCodeSource):
		return &RuleValidation{Field: tableSourceField, Message: "use an HTTPS URL for the source"}
	default:
		return &RuleValidation{
			Field: tablePatternField,
			Message: "start the pattern with ^, end it with $ and mark the code once with (?P<code>...), " +
				"where it has at least one character",
		}
	}
}

func (d *LocalModelTable) clone() *LocalModelTable {
	if d == nil {
		return nil
	}
	cloned := *d
	cloned.Rows = slices.Clone(d.Rows)
	return &cloned
}

func (d *definition) indexNames(names productcatalog.Names) {
	if d.product != nil {
		names.Add(d.product)
	}
	if d.table != nil {
		for _, p := range d.table.models {
			names.Add(p)
		}
	}
}

func (d *definition) modelNameConflict(names productcatalog.Names, bundled map[familyModel]string) error {
	if d.table == nil {
		return nil
	}
	for i, p := range d.table.models {
		// An upgrade may add this model to the bundled family. Keep the private
		// product ID available for decisions already saved against it.
		sameModel := bundled[familyModel{p.Relations.Parent, strings.ToLower(p.Name)}]
		if names.HasID(p.ID) || names.Conflict(p, sameModel) ||
			names.Repeated(p, sameModel) || d.product != nil && strings.EqualFold(p.Name, d.product.Name) {
			return &RuleValidation{
				Row: d.table.rows[i], Field: "model", Message: "this model name or ID conflicts with a product",
			}
		}
	}
	return nil
}
