// Package docs embeds the map of the old WordPress addresses for the redirect rules.
package docs

import _ "embed"

// URLs is urls.csv: type,old_url,id,slug,seo_title — every address of the old site.
//
//go:embed urls.csv
var URLs []byte
