; Outline queries for YAML.
;
; Every mapping pair is a declaration: its key is the name, and its range is
; the key plus the value that belongs to it. Patterns are unanchored — mappings
; nest inside mappings and inside sequence items (a GitHub Actions `steps:`
; entry is a mapping), and ranges decide the indentation just as they do for
; HCL blocks.
;
; Sequence items themselves bind no key, so they are not captured; the mapping
; pairs inside them are, carrying the labels a reader navigates by.
;
; Comments are not matched here — the grammar's `comment` node is a preceding
; sibling and docStart() attaches it to the pair below.

(block_mapping_pair) @def.key
