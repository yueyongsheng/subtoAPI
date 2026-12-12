package openai

import (
	_ "embed"
	"strings"
)

// GPT62ModelID recognizes only the two published IDs and existing local
// effort/compact suffixes. Invalid effort levels remain identifiable so they
// can be rejected before a request reaches the upstream.
func GPT62ModelID(model string) string {
	return matchAstraSolModelID(model, "gpt-6.2-astra", "gpt-6.2-sol")
}

const GPT63Astra = "gpt-6.3-astra"

func IsGPT63Astra(model string) bool { return GPT63ModelID(model) != "" }

// AstraSolModelID resolves public IDs and local effort suffixes for the
// GPT-6.2 Astra/Sol and GPT-6.3 Astra request and pricing paths.
func AstraSolModelID(model string) string {
	if id := GPT63ModelID(model); id != "" {
		return id
	}
	return GPT62ModelID(model)
}

func matchAstraSolModelID(model string, ids ...string) string {
	canonical := CanonicalizeOpenAIModelAliasSpelling(model)
	for _, id := range ids {
		if canonical == id {
			return id
		}
		if suffix, ok := strings.CutPrefix(canonical, id+"-"); ok {
			switch suffix {
			case "none", "minimal", "low", "medium", "high", "xhigh", "max", "openai-compact":
				return id
			}
		}
	}
	return ""
}

func IsGPT62ModelSpelling(model string) bool { return GPT62ModelID(model) != "" }

// Official Codex descriptors from openai/codex commit
// bb6b4b63b9df5432f4f45c90072d7823764ced00, codex-rs/models-manager/models.json.
// They are distinct from the public API's context/effort documentation.
//
//go:embed codex_gpt62_astra.json
var CodexGPT62AstraMetadata []byte

//go:embed codex_gpt62_sol.json
var CodexGPT62SolMetadata []byte

func AstraSolCodexMetadata(model string) []byte {
	if IsGPT63Astra(model) {
		return CodexGPT63AstraMetadata
	}
	return GPT62CodexMetadata(model)
}

func GPT62CodexMetadata(model string) []byte {
	switch GPT62ModelID(model) {
	case "gpt-6.2-astra":
		return CodexGPT62AstraMetadata
	case "gpt-6.2-sol":
		return CodexGPT62SolMetadata
	default:
		return nil
	}
}
