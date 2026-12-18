package core

import "regexp"

var (
	secretAssign = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|口令|密码)(\s*[:=：]\s*|"\s*:\s*")([^\s"',;]+)`)
	jwtRe        = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	alnumRun     = regexp.MustCompile(`[A-Za-z0-9]+`)
	privateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
)

// Redact 把疑似口令、JWT、密钥、私钥打码。
func Redact(text string) string {
	text = secretAssign.ReplaceAllString(text, "${1}${2}<已打码>")
	text = jwtRe.ReplaceAllString(text, "<jwt已打码>")
	// 24 位以上、同时含大小写字母和数字的连续字母数字串当成疑似密钥
	text = alnumRun.ReplaceAllStringFunc(text, func(s string) string {
		if len(s) < 24 {
			return s
		}
		var up, low, dig bool
		for _, c := range s {
			switch {
			case c >= 'A' && c <= 'Z':
				up = true
			case c >= 'a' && c <= 'z':
				low = true
			case c >= '0' && c <= '9':
				dig = true
			}
		}
		if up && low && dig {
			return "<疑似密钥已打码>"
		}
		return s
	})
	return privateKeyRe.ReplaceAllString(text, "<私钥已打码>")
}
