# Model codes

Some devices put a short model code in their network name or announce it over mDNS. A table maps the codes of one
maker to products. Tables are plain data in `internal/identity/assets/model-codes-*.yaml`; adding one needs no Go code.

Each table names:

- where the code is found (`network_name` or `mdns.device`), and the pattern that captures it
- the product for each code, and the product family for a code that is not in the table
- the required adapter maker, or, for reported codes, the known makers the rule accepts
- the source of the list and its license

A model that the device itself reports takes precedence over a code in its name. Matching is case-insensitive.
Tables preserve the source spelling, including commas in codes such as `Mac14,2`, and reject case-only duplicates.
A code in a network name always requires a current, matching adapter maker.

## Roborock

The code is the last part of the name, such as `a70` in `roborock-vacuum-a70` for the S8 Pro Ultra. It counts for an
appliance with a current Roborock adapter sighting. The name format has been verified on an a70. We assume that the
other models use it the same way.

The codes come from a [pinned extract](../scripts/roborock/upstream.json) of python-roborock, under the
[Apache 2.0 license](../internal/productrules/LICENSE.python-roborock).

To update the list:

1. Run `make roborock-refresh ROBOROCK_COMMIT=<full-sha>`. It reads the upstream file as data and prints the added,
   changed and removed codes.
2. Review shared codes and aliases in [decisions.json](../scripts/roborock/decisions.json). If a decision no longer
   matches upstream, correct it and run the refresh again.
3. Add new codes to [products.json](../scripts/roborock/products.json). Use the existing product ID if the model is
   already there. Never remove an ID or its codes: saved decisions refer to them. When upstream drops a code, the name
   gives the family again and the product stays in the catalog.
4. Run `make roborock-generate`, `make product-docs` and `make roborock-check`.

## Apple Mac and HomePod

A code in the model field of an eligible mDNS device report can identify a Mac or HomePod. An unknown adapter
maker, including a private address, is allowed. A known maker must be Apple or one of the Apple names in the table.
The same model code can identify the host when it comes from a reviewed AirPlay or RAOP advertisement.
For an unmapped code, the host list shows Apple Mac or HomePod and retains the reported code in the details.

The codes come from a [pinned AppleDB extract](../scripts/appledb/upstream.json) under the
[MIT license](../internal/productrules/LICENSE.appledb). The reader uses the `identifier` field of released Mac and
HomePod hardware. It skips accessories, simulators, virtual machines, development hardware, and older identifiers
that have no two-part model code. The archive's commit date is the cutoff for released hardware.

When variants share an identifier, the display name keeps what they have in common, including the range of model
years when the code spans several releases. The generator ignores the China Mainland suffix and uses common
qualifiers for rack, server, and other variants. [Reviewed decisions](../scripts/appledb/decisions.json) cover
ambiguous names, aliases, and an identifier that conflicts with Apple's support pages.

1. Run `make appledb-refresh MODEL_COMMIT=<full-sha>` to fetch the pinned archive and print the added, changed, and
   removed codes. The refresh checks the full download and the license before updating the extract.
2. Review upstream changes, update [decisions.json](../scripts/appledb/decisions.json) as needed, and add new codes
   to [products.json](../scripts/appledb/products.json). Keep existing IDs and their registered codes so saved
   decisions and retired products remain valid. An unmapped code gives the family. Rerun the refresh to save
   the reviewed changes.
3. Run `make appledb-generate`, `make product-docs`, and `make model-codes-check`.

The weekly workflow reads both upstream lists and reports changes without writing files. Generation and drift
checks run offline from the committed snapshots.
