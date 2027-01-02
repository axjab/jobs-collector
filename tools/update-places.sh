#!/usr/bin/env bash
# Rebuild the place, postal and country lists of internal/proximity from
# GeoNames (CC BY 4.0). Needs network access; never part of `just check`.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly OUT_DIR="$ROOT_DIR/internal/proximity"
readonly DUMP_URL=https://download.geonames.org/export/dump/CA.zip
readonly POSTAL_URL=https://download.geonames.org/export/zip/CA.zip
readonly WORLD_URL=https://download.geonames.org/export/dump/cities500.zip
readonly COUNTRY_URL=https://download.geonames.org/export/dump/countryInfo.txt
readonly ADMIN_URL=https://download.geonames.org/export/dump/admin1CodesASCII.txt

main() {
    work=$(mktemp -d "$OUT_DIR/.update.XXXXXX")
    trap 'rm -rf "$work"' EXIT

    curl -fsSL -o "$work/dump.zip" "$DUMP_URL"
    curl -fsSL -o "$work/postal.zip" "$POSTAL_URL"
    curl -fsSL -o "$work/world.zip" "$WORLD_URL"
    curl -fsSL -o "$work/countryInfo.txt" "$COUNTRY_URL"
    curl -fsSL -o "$work/admin1.txt" "$ADMIN_URL"

    unzip -p "$work/dump.zip" CA.txt | places >"$work/places.tsv"
    unzip -p "$work/postal.zip" CA.txt | postal >"$work/postal.tsv"
    unzip -p "$work/world.zip" cities500.txt >"$work/cities.txt"
    {
        world "$work/cities.txt"
        aliases "$work/cities.txt"
    } >"$work/world.tsv"
    countries <"$work/countryInfo.txt" >"$work/countries.tsv"
    states <"$work/admin1.txt" >"$work/states.tsv"

    local name
    local names=(places.tsv postal.tsv world.tsv countries.tsv states.tsv)
    for name in "${names[@]}"; do
        if [[ ! -s $work/$name ]]; then
            echo "empty result: $name" >&2
            exit 1
        fi
    done
    for name in "${names[@]}"; do
        mv "$work/$name" "$OUT_DIR/$name"
    done
}

# places writes region, name, lat, lon. Order is meaningful, as the first row
# of a name wins: populated places before areas, larger population first.
places() {
    awk -F '\t' -v OFS='\t' '
        BEGIN {
            split("01 AB 02 BC 03 MB 04 NB 05 NL 07 NS 08 ON 09 PE 10 QC 11 SK 12 YT 13 NT 14 NU", pairs, " ")
            for (i = 1; i in pairs; i += 2) region[pairs[i]] = pairs[i + 1]
        }
        !($11 in region) { next }
        ($7 == "P" && $8 !~ /^PPL(H|Q|W|CH)$/) || ($7 == "L" && $8 == "AREA") {
            print ($7 == "P" ? 0 : 1), $15 + 0, $1, region[$11], $2, sprintf("%.4f", $5), sprintf("%.4f", $6)
        }
    ' |
        LC_ALL=C sort -t $'\t' -k1,1n -k2,2nr -k3,3n |
        cut -f4-
}

# postal writes the three-character postal prefix, lat, lon.
postal() {
    awk -F '\t' -v OFS='\t' '{ print $2, $10, $11 }'
}

# world writes country, region, name, lat, lon for places outside Canada, larger
# population first. Region is the state code, kept for the United States only.
world() {
    awk -F '\t' -v OFS='\t' '
        $9 != "CA" {
            row = $9 OFS ($9 == "US" ? $11 : "")
            at = sprintf("%.4f", $5) OFS sprintf("%.4f", $6)
            print $15 + 0, $1, row, $2, at
            if ($3 != $2 && $3 != "") print $15 + 0, $1, row, $3, at
        }
    ' "$1" |
        LC_ALL=C sort -t $'\t' -k1,1nr -k2,2n |
        cut -f3-
}

# aliases writes the other names of cities over a million people, such as
# Bangalore. It follows world, so a primary name always wins.
aliases() {
    LC_ALL=C awk -F '\t' -v OFS='\t' '
        $9 != "CA" && $15 >= 1000000 {
            n = split($4, names, ",")
            for (i = 1; i <= n; i++)
                if (names[i] ~ /^[A-Za-z][A-Za-z .-]+$/)
                    print $15 + 0, $9, ($9 == "US" ? $11 : ""), names[i], sprintf("%.4f", $5), sprintf("%.4f", $6)
        }
    ' "$1" |
        LC_ALL=C sort -t $'\t' -k1,1nr |
        cut -f2-
}

# countries writes code, name.
countries() {
    awk -F '\t' -v OFS='\t' '!/^#/ { print $1, $5 }'
}

# states writes the code and name of each US state.
states() {
    awk -F '\t' -v OFS='\t' 'sub(/^US\./, "", $1) { print $1, $2 }'
}

main "$@"
