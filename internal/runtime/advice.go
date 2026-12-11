package runtime

import (
	"strings"
)

// Advice is a local, advisory classification. It cannot authorize an action.
type Advice uint8

const (
	AdviceUnknown Advice = iota
	AdviceReadDisclosure
	AdviceSensitivePath
	AdviceFileCreation
	AdviceHostExecution
	AdviceRetainedShell
	AdviceEmbeddedCode
)

// Review is a copy of one pending request's display data and advice.
type Review struct {
	ID     string
	Detail string
	Advice Advice
}

func classifyRequest(tool string, args any) Advice {
	switch a := args.(type) {
	case ReadArgs:
		if tool == "read" {
			if looksSensitive(a.Path) {
				return AdviceSensitivePath
			}
			return AdviceReadDisclosure
		}
	case WriteArgs:
		if tool == "write" {
			if looksSensitive(a.Path) {
				return AdviceSensitivePath
			}
			return AdviceFileCreation
		}
	case ExecArgs:
		if tool == "exec" {
			return AdviceHostExecution
		}
	case ShellArgs:
		if tool == "sh" {
			if a.Persistent != nil && *a.Persistent {
				return AdviceRetainedShell
			}
			return AdviceHostExecution
		}
	case NodeArgs:
		if tool == "node" {
			switch a.Runtime {
			case "moejs", "":
				return AdviceEmbeddedCode
			case "node", "bun":
				return AdviceHostExecution
			}
		}
	}
	return AdviceUnknown
}

// This is a filename hint, not a check for secrets. Never open files here:
// the path may be an alias and apparently ordinary files may also be private.
func looksSensitive(path string) bool {
	for _, part := range strings.FieldsFunc(strings.ToLower(path), func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		part = strings.TrimRight(part, " .")
		switch part {
		case ".env", ".ssh", ".aws", ".gnupg", ".git", ".kube", ".docker",
			".npmrc", ".netrc", ".pypirc", ".git-credentials", "credentials",
			"credentials.json", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa":
			return true
		}
		if strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") ||
			strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".pfx") ||
			strings.HasSuffix(part, ".p12") {
			return true
		}
	}
	return false
}
