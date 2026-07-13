#!/usr/bin/env bash
set -euo pipefail

: "${BASE_URL:?set BASE_URL, for example http://127.0.0.1:8080}"
: "${ADMIN_TOKEN:?set ADMIN_TOKEN}"
TARGET_URL="${TARGET_URL:-https://example.com/a/very/long/link?q=1}"

base_url="${BASE_URL%/}"
curl --fail --silent --show-error "${base_url}/readyz" >/dev/null

response="$({
  curl --silent --show-error \
    --request POST "${base_url}/api/v1/links" \
    --header "Authorization: Bearer ${ADMIN_TOKEN}" \
    --header "Content-Type: application/json" \
    --data "$(printf '%s' "${TARGET_URL}" | sed 's/\\/\\\\/g; s/"/\\"/g' | sed 's/^/{\"url\":\"/; s/$/\"}/')" \
    --write-out $'\n%{http_code}'
})"

body="${response%$'\n'*}"
create_status="${response##*$'\n'}"
if [[ "${create_status}" != "201" && "${create_status}" != "200" ]]; then
  printf 'create failed: HTTP %s\n%s\n' "${create_status}" "${body}" >&2
  exit 1
fi

short_url="$(printf '%s' "${body}" | sed -n 's/.*"short_url":"\([^"]*\)".*/\1/p')"
if [[ -z "${short_url}" ]]; then
  printf 'short_url missing from response: %s\n' "${body}" >&2
  exit 1
fi

headers="$(mktemp)"
trap 'rm -f "${headers}"' EXIT
curl --silent --show-error --output /dev/null --dump-header "${headers}" --max-redirs 0 "${short_url}"

redirect_status="$(awk 'NR == 1 {print $2}' "${headers}")"
location="$(grep -i '^Location:' "${headers}" | head -n 1 | sed 's/^[^:]*:[[:space:]]*//; s/\r$//')"
cache_control="$(grep -i '^Cache-Control:' "${headers}" | head -n 1 | sed 's/^[^:]*:[[:space:]]*//; s/\r$//')"

[[ "${redirect_status}" == "302" ]] || { echo "expected 302, got ${redirect_status}" >&2; exit 1; }
[[ "${location}" == "${TARGET_URL}" ]] || { echo "Location mismatch: ${location}" >&2; exit 1; }
[[ "${cache_control}" == "no-store" ]] || { echo "Cache-Control mismatch: ${cache_control}" >&2; exit 1; }

printf 'PASS\nshort_url=%s\ntarget_url=%s\n' "${short_url}" "${TARGET_URL}"

