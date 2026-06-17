# Odysee Sitemap Generator
[![Build Status](https://app.travis-ci.com/OdyseeTeam/sitemap-generator.svg?token=6GPvhdnmp2bbM55sBtou&branch=master)](https://app.travis-ci.com/OdyseeTeam/sitemap-generator)
[![Latest release](https://badgen.net/github/release/OdyseeTeam/sitemap-generator)](https://github.com/OdyseeTeam/sitemap-generator/releases)

This tool builds sitemaps for https://odysee.com

# Requirements
- A Chainquery mysql connection (credentials or own instance)
- A web server if you want to serve the sitemaps

# Setup
- Get the latest release from the releases page on GitHub
- Create and fill `config.json` using [this example](config.json.example)

# Instructions

```
builds and uploads a sitemap for odysee.com

Usage:
  sitemap-generator [flags]

Flags:
      --embed-endpoint string     endpoint for embeds (default "https://odysee.com/$/embed/")
      --exclude-mature            skip mature/NSFW claims (default true)
      --exclude-mature-text       also skip mature claims by exact title/name/description terms (default true)
      --exclude-restricted        skip unlisted, private, members-only, and paywalled claims (default true)
  -h, --help                      help for sitemap-generator
      --include-content-loc       include direct video content_loc URLs
      --player-endpoint string    endpoint of the player (default "https://player.odycdn.com/")
      --ping-search-engines       ping search engines after generating sitemaps
      --print-claim-columns       print Chainquery claim table columns and exit
      --require-canonical-url     skip claims that cannot be converted to a canonical-style watch URL (default true)
      --sitemap-path-prefix string
                                  optional path prefix under the public sitemap root
      --sitemap-endpoint string   endpoint for embeds (default "https://sitemaps.odysee.com")
      --type string               type of sitemap to generate (global, monthly, weekly, daily, hourly (default "global")
      --website string            endpoint for embeds (default "https://odysee.com")
```

## Parallel testing

Use `--sitemap-path-prefix` to write a new sitemap tree beside the current production files:

```
./sitemap-generator --type hourly --sitemap-path-prefix 2026
```

That writes to `public/2026/hourly` and emits index URLs under `https://sitemaps.odysee.com/2026/hourly/...`.
Search engine pings are disabled by default on this branch; pass `--ping-search-engines` only for the final production path.

When Chainquery exposes `canonical_url` or `short_url`, the generator uses those paths directly. Older Chainquery snapshots that only have name/claim-id fields derive root watch URLs like `/video-name:a`; the fallback intentionally does not derive channel-qualified paths because this schema lacks the SDK's channel-signature-validity flag.

## Running from Source

Clone the repository and run `make`

## Contributing

Contributions to this project are welcome, encouraged, and compensated.

## Security

We take security seriously. Please contact [security@odysee.com](mailto:security@odysee.com) regarding any security issues.

## Contact

The primary contact for this project is [Niko Storni](https://github.com/nikooo777) (niko@odysee.com).
