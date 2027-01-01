# plugin-alphavantage

The Grodt plugin `alphavantage`: the market-data provider **Alpha Vantage**. It finds equities with
Alpha Vantage's `SYMBOL_SEARCH` and prices them with its `TIME_SERIES_DAILY` closes. It needs a key, from Alpha Vantage
directly or from RapidAPI's "Alpha Vantage" API.

## Install

1. In Grodt, Plugins, add it from the list or by its repository.
2. Or install it by hand:
   1. Download `alphavantage-vX.Y.Z.tar.gz` from the repository's release.
   2. Unpack it into Grodt's plugin folder (`/plugins` in the container, `PLUGINS_DIR` otherwise):
      `tar -C /path/to/plugins -xzf alphavantage-vX.Y.Z.tar.gz`. This gives `plugins/alphavantage/manifest.json` and
      `plugins/alphavantage/bin/<os>-<arch>`.
   3. Within a few seconds the plugin shows on the Plugins page. Any user enables it once, for the whole installation.
      It "needs setup" until the key is set (below). It then appears under "Market-data providers", where any user
      puts it before or after the others.

To update, replace the folder with the new release's. To remove, delete the folder. Quotes it stored stay, with
`alphavantage.alphavantage` as their provider; another provider carries on from the day after the last one.

## Settings

On the Plugins page, under "Settings and limits", Edit:

| Key | Label | |
|---|---|---|
| `apiKey` | API key, from RapidAPI or from Alpha Vantage | secret, required |
| `keySource` | Key from: rapidapi (the default) or alphavantage | empty is `rapidapi`; capitals and spaces do not matter |

### RapidAPI or Alpha Vantage directly

- **`rapidapi`** (the default): every request goes to `https://alpha-vantage.p.rapidapi.com/query` with the headers
  `X-RapidAPI-Key: <key>` and `X-RapidAPI-Host: alpha-vantage.p.rapidapi.com`. RapidAPI's free plan gives 5 requests
  a minute, 500 a day, and full output.
- **`alphavantage`**: every request goes to `https://www.alphavantage.co/query` with `apikey=<key>` in the query.
  A free key gives 25 requests a day (Alpha Vantage's documentation, checked 2026-11-20) and only compact output.

The key is never logged, nor put in an error: a note from Alpha Vantage that repeats it ("We have detected your API
key as …") shows `<key>` instead, and a failed connection's error leaves out the URL.

## What it does

- **Search** is one `SYMBOL_SEARCH` for what the user typed. It keeps the `Equity` and `ETF` matches whose symbol has
  a suffix of the table below and whose `4. region` is that suffix's region, in a currency (`8. currency`, `GBX`
  turned into `GBP`). The candidate's ticker is the symbol without the suffix; its code is the symbol.
- **Code** turns an equity (ticker, MIC, currency) into Alpha Vantage's symbol: the ticker plus the exchange's suffix
  (`VWCE` on `XETR` is `VWCE.DEX`). Before it trusts that symbol, it asks `SYMBOL_SEARCH` for it (one request) and
  needs a match with exactly that symbol, the exchange's region and the same currency; otherwise the answer is
  "cannot serve". Any user's code in Grodt wins over this, and Grodt does not ask Code for it.
- **History** is `TIME_SERIES_DAILY` for the code, whose closes are as traded: the close that day, never adjusted for
  later splits.
  - **Full or compact.** For all the days (`from` empty), or from a day more than 100 days ago, it asks
    `outputsize=full`. If Alpha Vantage answers that full output is a premium feature (a 200 with an `Information`
    that mentions `outputsize` or "premium feature"), it waits a second and asks `outputsize=compact`, the last 100
    trading days. This is decided from the answer, never from the setting: a direct premium key gets full output too.
    From a day within the last 100 days it asks `compact` at once, which is all it needs and a much smaller answer.
  - Each close (`4. close`, a string such as `"159.3400"`) is read into an exact decimal, never through a float.
  - A London listing (`.LON`) costs one more `SYMBOL_SEARCH`, as `TIME_SERIES_DAILY` does not say whether its prices
    are in pence: those in `GBX` are divided by 100 into pounds.
  - Days before `from` are dropped. Each day is the date Alpha Vantage gives, the exchange's trading day.
  - **Splits.** `SPLITS` for the code is one more request, asked for only when it can matter: when `from` is empty,
    or when two consecutive closes of the answer differ by 15% or more of the earlier and the later day is on or
    after `from` (the earlier day may be before `from`). It waits a second after the last request first, as the
    premium fallback does. Each split takes its date from
    `effective_date` and New and Old from `sdk.SplitFactor`; only splits from `from` on are reported, oldest first,
    and one with no readable day or factor is skipped. The answer always reports splits, an empty list when there are
    none. A throttled `SPLITS` throttles the whole answer; one refused as premium, an `Error Message`, or no `data`
    answers the prices with an empty split list; any other error is returned.
  - **Limit.** A split that moves the price by less than 15%, such as 11:10, is not seen by a daily run and can be
    added by hand in Grodt.

### The exchange table

Small and explicit; anything not in it is not found and not served.

| MIC | Suffix | Region in `SYMBOL_SEARCH` | Exchange | Seen |
|---|---|---|---|---|
| `XETR` | `.DEX` | `XETRA` | XETRA | suffix in the docs; region in a published answer, not live |
| `XFRA` | `.FRK` | `Frankfurt` | Frankfurt | live, 2026-11-21 |
| `XLON` | `.LON` | `United Kingdom` | London (`GBX` is turned into `GBP`) | live, 2026-11-21 |
| `XTSE` | `.TRT` | `Toronto` | Toronto Stock Exchange | live, 2026-11-21 |
| `XTSX` | `.TRV` | `Toronto Venture` | TSX Venture | suffix in the docs; region a guess |
| `XBOM` | `.BSE` | `India/Bombay` | BSE, Mumbai | live, 2026-11-21 |
| `XSHG` | `.SHH` | `Shanghai` | Shanghai | live, 2026-11-21 |
| `XSHE` | `.SHZ` | `Shenzhen` | Shenzhen | suffix in the docs; region a guess |

US listings are left out: their symbols have no suffix and their region is `United States`, which does not say
whether NYSE or NASDAQ. A guessed region that is wrong only makes that exchange's listings "not found"; the live
check below confirms XETRA.

### Limits and throttling

- The manifest declares the provider `alphavantage` with **5 requests a minute and 500 a day**, RapidAPI's free plan.
  With a direct free key, any user lowers the day to **25** (and the minute to 5 or less) on the Plugins page.
  Counts are per plugin: `plugin-yahoo`'s requests do not count here.
- Before every request the plugin takes a token (`Call.Limit("alphavantage").Take()`). A search costs 1 request; a
  nightly price run costs 2 per equity (Code and History), 3 for London, and 1 more when SPLITS is asked for (from
  empty or a jump of 15% or more whose later day is on or after `from`); a new equity's full history on a key without
  full output costs one more.
- **Throttling is "not ready", not an error.** Alpha Vantage and RapidAPI often throttle with HTTP 200 and a JSON body
  that has a `Note`, `Information` or `message` key instead of the data. The plugin returns `sdk.Throttled` for:
  - a refused token;
  - HTTP 429 (RapidAPI's per-minute limit and monthly quota), until its `Retry-After` when it sends one;
  - a 200 whose note speaks of a rate limit, frequency, "per minute/second/day", "sparingly" or a quota;
  - any other 200 note, except the two below.

  It waits a minute when the note speaks of a minute or a second, and an hour otherwise. Grodt's prices job then
  waits and asks again for the same equity. Search and Code have no "not ready" answer in the protocol, so they
  return the same error, and Grodt's search asks the next provider.
- **Not throttling, but errors** (so Grodt falls back to the next provider): a note about the key ("API key", e.g. the
  `demo` key's answer, or RapidAPI's "You are not subscribed to this API."), HTTP 401 and 403, an `Error Message`
  (such as an unknown symbol), and any other status.
- The note that full output is premium is neither: History falls back to compact (above).

## Development

The SDK `github.com/grodt-app/grodt/sdk` lives in the `sdk/` folder of the `grodt-app/grodt` repository. This plugin
needs SDK v1 and plugin API 2 (`apiVersion` 2 in `manifest.json`). `go.mod` requires it by its tag (`v1.0.0`, tag
`sdk/v1.0.0`). Until that tag exists, or to build against an SDK you are changing, use a **Go workspace that is not
committed** (`go.work` is in `.gitignore`):

```sh
cat > go.work <<'EOF'
go 1.27.5

use .

replace github.com/grodt-app/grodt/sdk v1.0.0 => /path/to/grodt/sdk
EOF
```

`go.mod` therefore never carries a `replace`, and nothing has to be taken out before a release. Without a `go.work`
file, Go fetches the SDK by its tag.

Checks, all run on your machine before you push:

```sh
gofmt -l .                  # prints nothing
go vet ./...
go test ./...               # against the responses in testdata/
go tool grodt-plugin build . # bin/linux-arm64, bin/linux-amd64, bin/darwin-arm64
```

### The test responses

Recorded from `www.alphavantage.co` with Alpha Vantage's public `apikey=demo` on 2026-11-21, stored as sent (the two
full series gzipped):

- `search-tesco.json`, `search-ba.json`, `search-saic.json`: `SYMBOL_SEARCH` for `tesco`, `BA` and `SAIC`;
- `daily-ibm-compact.json`: `TIME_SERIES_DAILY` of `IBM`, compact;
- `daily-mbg-dex-full.json.gz`, `daily-tsco-lon-full.json.gz`: `TIME_SERIES_DAILY` of `MBG.DEX` and `TSCO.LON`, full;
- `demo-key.json`: the `demo` key's answer to any other request.

Crafted, as no key was at hand to provoke them (named `crafted-*.json`): the per-minute `Note`, the per-day
`Information` (with a key in it), the `Information` that full output is premium, RapidAPI's `message` bodies (rate
limit, monthly quota, not subscribed) and an `Error Message`. Their texts follow Alpha Vantage's and RapidAPI's usual
answers and the live app's client; the live check confirms the premium one with a direct free key.

The `demo` key answers only the exact URLs of Alpha Vantage's documentation, parameters in the same order.

### The live check, by hand

Once before each release, and whenever Alpha Vantage seems to have changed. The key comes from the environment and
is never printed:

```sh
read -rs ALPHAVANTAGE_KEY && export ALPHAVANTAGE_KEY
ALPHAVANTAGE_KEY_SOURCE=rapidapi go test -run Live -v ./...      # or alphavantage for a direct key
```

It sends four requests (five when full output is premium): search, code and the daily series 15 seconds apart, and
`SPLITS` a second after the last daily request (the premium fallback waits a second too). It searches for VWCE and
expects `VWCE` on `XETR` in `EUR` with the code `VWCE.DEX`, checks the code of that equity, then fetches its whole
history and splits, logging the first two and last three days and the splits. Run it with a direct free key too, to
see the compact fallback. Never run it in a loop. Not run yet: no key was available when the plugin was written.

### A build against recorded answers

`baseURL`, set at link time, replaces both hosts; no setting can change it. It is how the plugin was shown in a real
Grodt without a key: `go build -ldflags "-X main.baseURL=http://127.0.0.1:58951" -o <plugins>/alphavantage/bin/linux-arm64 .`
with a local server answering `/query`. Never ship such a build.

## Release

1. In `grodt`, tag the SDK if its tag does not exist yet, for example `git tag sdk/v1.0.0 && git push origin sdk/v1.0.0`.
2. Here, ignoring any `go.work`: `GOWORK=off go get github.com/grodt-app/grodt/sdk@v1.0.0 && GOWORK=off go mod tidy`.
   This sets the required version and writes the SDK's checksums into `go.sum`. Commit both files.
3. Set `version` in `manifest.json` to the new version, for example `0.1.0`, and commit.
4. Add a section `## X.Y.Z` to `CHANGELOG.md` with what changed, and commit: the release workflow fails without it.
5. Run the live check.
6. Tag and push: `git tag v0.1.0 && git push origin v0.1.0`.

The workflow `release.yml` checks that the tag is `v` plus the manifest's version. It runs vet and the tests, builds
the three binaries with `go tool grodt-plugin build .`, and attaches `alphavantage-v0.1.0.tar.gz` (the folder
`alphavantage/` with `manifest.json` and `bin/`) to the release. The workflow `ci.yml` runs the
same checks on every push and pull request to `main` and on demand.

## License

MIT: see [LICENSE](LICENSE).
