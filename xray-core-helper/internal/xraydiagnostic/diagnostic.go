// Package xraydiagnostic projects Xray test failures without exposing config
// values. Only recognized error phrases and numeric source positions survive;
// arbitrary command output, quoted values and config snippets never do.
package xraydiagnostic

import (
	"regexp"
	"strings"
	"sync"
)

// Capture bounds combined stdout/stderr even if the child produces unlimited
// output. Exec may write the two streams concurrently.
type Capture struct {
	mu   sync.Mutex
	data []byte
}

func (c *Capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	const limit = 64 << 10
	n := min(len(p), limit-len(c.data))
	c.data = append(c.data, p[:n]...)
	return len(p), nil
}

func (c *Capture) Summary() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Summary(c.data)
}

var phrases = regexp.MustCompile(`(?i)failed to (?:read|load|parse|build|open|decode|create|find|initialize|resolve|start|listen) (?:the |a |an )?(?:configuration|config|routing|router|inbound|outbound|proxy|transport|internet|security|tls|reality|certificate|private key|public key|geosite|geoip|ip list|domain list|file|asset|rule|listener|dns|log)(?: (?:config|settings))?|invalid (?:character|port|address|ip|cidr|uuid|user|password|private key|public key|short id|domain|regexp|regex|rule|field|type|value|config|configuration|protocol|network)|unknown (?:field|protocol|transport|security|network|config id)|unsupported (?:protocol|transport|security|network|type)|cannot unmarshal|unexpected (?:end of JSON input|EOF)|syntax error|no such file or directory|permission denied|address already in use|connection refused|(?:list|file|entry|rule|tag|outbound|inbound) not found|not found in (?:geoip|geosite)|empty (?:config|configuration|list|rule|tag|address)|missing (?:field|port|address|tag|protocol)|duplicate (?:tag|rule)|at line [0-9]{1,8}(?: char(?:acter)? [0-9]{1,8})?|line [0-9]{1,8}(?:[:,] (?:column )?[0-9]{1,8})?|offset [0-9]{1,8}`)

func Summary(output []byte) string {
	matches := phrases.FindAllString(string(output), -1)
	seen := make(map[string]bool)
	var parts []string
	for _, match := range matches {
		match = strings.ToLower(match)
		if !seen[match] {
			parts = append(parts, match)
			seen[match] = true
		}
		if len(parts) == 12 {
			break
		}
	}
	if len(parts) == 0 {
		return "Xray отклонил конфигурацию; вывод не содержит распознанной безопасной причины."
	}
	return strings.Join(parts, " > ")
}
