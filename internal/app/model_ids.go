package app

import "strings"

// modelPrefixes gives every provider a short, stable prefix for its model IDs.
// Prefixes already present in upstream IDs (or-, oc2a-, blockrun-, ...) are
// reused so the public catalogue does not change for those providers.
var modelPrefixes = map[string]string{
	"a2a":              "a2a",
	"perplexity":       "pplx",
	"pplx-proxy":       "pplx",
	"duckai":           "dk",
	"deepai":           "dp",
	"quillbot":         "qb",
	"yqcloud":          "yq",
	"jimmy":            "jm",
	"opencode-zen":     "oc2a",
	"opencode-go":      "oc2ago",
	"openrouter":       "or",
	"orcarouter":       "orc",
	"groq":             "gq",
	"google-ai-studio": "gs",
	"nvidia-nim":       "nv",
	"zai":              "zai",
	"mistral":          "mi",
	"cloudflare-ai":    "cf",
	"cohere-trial":     "coh",
	"requesty":         "rq",
	"aihubmix":         "ah",
	"anyapi":           "any",
	"beatapi":          "beat",
	"iflytek-spark":    "spark",
	"vlm-run":          "vlm",
	"runcrate":         "run",
	"freellmpool":      "pool",
	"free-llm-router":  "flr",
	"ollama":           "ollama",
	"lmstudio":         "lms",
	"llamacpp":         "llamacpp",
	"9routerx":         "9r",
	"freellmapi":       "flm",
	"kilo":             "kilo",
	"ovh":              "ovh",
	"blockrun":         "blockrun",
	"pollinations":     "pll",
	"antigravity":      "ag",
	"kiro":             "ki",
	"cline":            "cl",
	"codebuddy":        "cb",
	"minimax-code":     "mm",
	"devin":            "dv",
	"qoder":            "qd",
	"copilot-cli":      "cp",
	"cursor":           "cu",
	"hermes":           "hm",
	"omniroute":        "om",
	"qoder2api":        "q2",
	"windsurfapi":      "ws",
	"copilot-api":      "ca",
	"cursor-api-proxy": "cr",
	"codearts2api":     "cs",
	"cli2api":          "cl2",
	"workbuddy2api":    "wb",
}

// legacyUnprefixedIDs are public aliases that predate provider namespacing
// and must keep their exact spelling.
var legacyUnprefixedIDs = map[string]bool{
	"orfree": true, "orcafree": true, "vlmfree": true,
	"omni-free": true, "qoder2-free": true, "devin2-free": true,
	"copilot2-free": true, "cursor2-free": true, "wb2-free": true, "cli2-free": true,
	"grfree": true, "gsfree": true, "nimfree": true, "zaifree": true,
	"mistralfree": true, "cfaifree": true, "cohfree": true, "reqfree": true,
	"ahfree": true, "anyfree": true, "beatfree": true, "sparkfree": true, "runfree": true,
}

// PrefixModelID returns the public model ID for a provider. IDs that already
// carry the provider prefix, or that are documented legacy aliases, are left
// intact.
func PrefixModelID(provider, id string) string {
	prefix := modelPrefixes[provider]
	if prefix == "" || legacyUnprefixedIDs[id] || strings.HasPrefix(id, prefix+"-") {
		return id
	}
	return prefix + "-" + id
}

// NormalizeModelID strips a known provider prefix so legacy and prefixed IDs
// both keep working at call sites.
func NormalizeModelID(id string) string {
	index := strings.Index(id, "-")
	if index <= 0 {
		return id
	}
	prefix := id[:index]
	for _, known := range modelPrefixes {
		if known == prefix {
			return id[index+1:]
		}
	}
	return id
}
