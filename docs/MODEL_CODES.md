# Model codes

Some devices put a short model code in their network name or announce it over mDNS. A table maps the codes of one
maker to products. Tables are plain data in `internal/identity/assets/model-codes-*.yaml`; adding one needs no Go code.

Each table names:

- where the code is found (`network_name` or `mdns.device`), and the pattern that captures it
- the product for each code, and the product family for a code that is not in the table
- the adapter maker that has to agree
- the source of the list and its license

A model that the device itself reports takes precedence over a code in its name.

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

A weekly workflow compares the list with upstream and fails when it has changed.
