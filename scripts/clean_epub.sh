#!/bin/bash
# Clean pandoc-converted EPUB markdown files.
# Usage: ./clean_epub.sh *.md

set -euo pipefail

for f in "$@"; do
  [[ "$f" == *.md ]] || continue
  echo "Cleaning: $f"

  perl -i -0777 -pe '
    # ── Colon fences ──
    # Remove ::: / :::: lines (with or without attributes)
    s/^:{3,}.*$//gm;

    # ── Index terms ──
    # Remove invisible index anchors: []{#id... data-type="indexterm"...}
    s/\[\]\{#[^}]*?data-type="indexterm"[^}]*?\}\s*//gs;

    # ── Footnote references ──
    # Single ref:  \[[N](chXX.html#...){...noteref...}\] -> [N]
    # Multi ref:   \[[N](...){...}, [M](...){...}\] -> [N, M]
    # Handles multiline attributes (xmlns, data-type, etc.)
    # First, normalize: any [N](chXX.html#...){...} -> [N]
    s/\[(\d+)\]\(ch\d+\.html\#[^)]*\)\{[^}]*\}/[$1]/gs;
    # Inline note markers: ^[i](url){...}^ -> remove
    s/\^?\[([ivxlc]+)\]\([^)]*\)\{[^}]*?\}\^?//gs;
    # Unwrap escaped brackets: \[...\] -> [...]
    s/\\\[/[/g;
    s/\\\]/]/g;
    # Collapse double brackets from above: [[N]] -> [N]
    s/\[\[(\d[\d, ]*)\]\]/[$1]/g;
    # Normalize multi-ref lists: [[5], [6]] -> [5, 6]
    s/\[(\[[\d, ]+\](?:,\s*\[[\d, ]+\])*)\]/"[" . join(", ", $1 =~ m#(\d+)#g) . "]"/ge;

    # ── Span attributes ──
    # [Chapter N. ]{.label} -> Chapter N.
    s/\[Chapter\s+(\d+)\.\s*\]\{\.label\}/Chapter $1. /g;
    # [Part X. ]{.label} -> Part X.
    s/\[Part\s+([IVX]+)\.\s*\]\{\.label\}/Part $1. /g;
    # [text]{.keep-together} -> text
    s/\[([^\]]*)\]\{\.keep-together\}/$1/g;
    # [text]{.classname} -> text  (any remaining span classes)
    s/\[([^\]]*)\]\{\.[\w-]+\}/$1/g;

    # ── Block/element attributes ──
    # {#id}, {.class}, {data-type="..."}, {epub:type="..."}, {pdf-bookmark="..."}
    s/\{#[\w-]+\}//g;
    s/\{\.[\w-]+\}//g;
    s/\{data-type="[^"]*"\}//g;
    s/\{epub:type="[^"]*"\}//g;
    s/\{pdf-bookmark="[^"]*"\}//g;
    # Compound attribute blocks: {.section .chapter data-type="..." ...}
    s/\{[^}]*(?:data-type|epub:type|pdf-bookmark)[^}]*\}//gs;

    # ── Code callouts ──
    # [![N](assets/N.png)](#co_...){#callout_... .co} -> **(N)**
    s/\[!\[(\d+)\]\(assets\/\d+\.png\)\]\(#[^)]*\)\{[^}]*\}/**($1)**/g;

    # ── Endnotes / bibliography ──
    # [[N](chXX.html#...-marker)] -> [N]
    s/\[\[(\d+)\]\(ch\d+\.html#[^)]*-marker\)\]/[$1]/g;
    # [[N](partXX.html#...)] -> [N]
    s/\[\[(\d+)\]\(part\d+\.html#[^)]*\)\]/[$1]/g;

    # ── ORM / publisher attributes ──
    s/\{\.orm:[^}]*\}//g;

    # ── Leftover noise ──
    s/xmlns:htmlbook="[^"]*"\n?//g;
    s/data-type="noteref"[^}]*\}//g;
    s/\[\]\{\}//g;

    # ── Whitespace cleanup ──
    # Remove trailing whitespace
    s/[ \t]+$//gm;
    # Collapse 3+ blank lines to 2
    s/\n{3,}/\n\n/g;
  ' "$f"

  # Clean stray brackets in headings (not part of links)
  perl -i -pe 's/^(#+ .*)/$x=$1; $x=~s#\[([^\]]*)\](?!\()#$1#g; $x/e' "$f"

done

echo "Done."
