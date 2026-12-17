// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"sort"
	"strings"

	"kive/conf"
)

func applyManifestCertsBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"certs block must not have an identifier")
	}
	if m.Certs == nil {
		m.Certs = map[string]ManifestCert{}
	}
	for _, stmt := range b.Body {
		cb, ok := stmt.(*conf.Block)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"certs body only allows cert blocks").
				WithHint(`e.g. tls { pkcs8(false); one(false); };`)
		}
		if cb.ID != "" {
			return conf.Err(path, cb.NamePos.Line, cb.NamePos.Column,
				"cert entries must not have an identifier")
		}
		entry := m.Certs[cb.Name]
		var sawPKCS8, sawOne, sawSubject bool
		known := []string{"external", "pkcs8", "one", "subject", "pkcs12", "jks", "keystore_secret", "keystore_alias"}
		for _, inner := range cb.Body {
			switch s := inner.(type) {
			case *conf.Call:
				switch s.Name {
				case "external":
					v, err := conf.SingleBoolArg(s, path)
					if err != nil {
						return err
					}
					entry.External = v
				case "pkcs8":
					v, err := conf.SingleBoolArg(s, path)
					if err != nil {
						return err
					}
					entry.PKCS8 = v
					sawPKCS8 = true
				case "one":
					v, err := conf.SingleBoolArg(s, path)
					if err != nil {
						return err
					}
					entry.One = v
					sawOne = true
				case "pkcs12":
					v, err := conf.SingleBoolArg(s, path)
					if err != nil {
						return err
					}
					entry.PKCS12 = v
				case "jks":
					v, err := conf.SingleBoolArg(s, path)
					if err != nil {
						return err
					}
					entry.JKS = v
				case "keystore_secret":
					text, err := conf.SingleStringArg(s, path)
					if err != nil {
						return err
					}
					if !manifestToken(text) {
						return conf.Err(path, s.NamePos.Line, s.NamePos.Column, "keystore_secret must name a job secret")
					}
					entry.KeystoreSecret = text
				case "keystore_alias":
					text, err := conf.SingleStringArg(s, path)
					if err != nil {
						return err
					}
					if strings.TrimSpace(text) == "" {
						return conf.Err(path, s.NamePos.Line, s.NamePos.Column, "keystore_alias must not be empty")
					}
					entry.KeystoreAlias = text
				default:
					return conf.UnknownSetting(path, s.NamePos, s.Name, known)
				}
			case *conf.Block:
				if s.Name != "subject" {
					return conf.UnknownSetting(path, s.NamePos, s.Name, known)
				}
				subject, err := parseCertSubjectBlock(s, path)
				if err != nil {
					return err
				}
				entry.Subject = subject
				sawSubject = true
			default:
				return conf.Err(path, inner.Pos().Line, inner.Pos().Column,
					"cert body only allows calls and subject { ... }")
			}
		}
		if entry.External && (sawPKCS8 || sawOne || sawSubject) {
			return conf.Err(path, cb.NamePos.Line, cb.NamePos.Column,
				fmt.Sprintf("cert %q: external(true) cannot be combined with pkcs8, one, or subject", cb.Name)).
				WithHint(`use external(true); alone, or omit external for generated certs`)
		}
		if (entry.PKCS12 || entry.JKS) && strings.TrimSpace(entry.KeystoreSecret) == "" {
			return conf.Err(path, cb.NamePos.Line, cb.NamePos.Column,
				fmt.Sprintf("cert %q: pkcs12/jks requires keystore_secret(...)", cb.Name))
		}
		if entry.KeystoreSecret != "" && !entry.PKCS12 && !entry.JKS {
			return conf.Err(path, cb.NamePos.Line, cb.NamePos.Column,
				fmt.Sprintf("cert %q: keystore_secret requires pkcs12(true) or jks(true)", cb.Name))
		}
		m.Certs[cb.Name] = entry
	}
	return nil
}

func parseCertSubjectBlock(b *conf.Block, path string) (CertSubject, error) {
	if b.ID != "" {
		return CertSubject{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"subject block must not have an identifier")
	}
	var subject CertSubject
	known := []string{
		"common_name", "organization", "organizational_unit", "country", "province", "locality",
	}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return CertSubject{}, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"subject body only allows field calls")
		}
		var target *string
		switch c.Name {
		case "common_name":
			target = &subject.CommonName
		case "organization":
			target = &subject.Organization
		case "organizational_unit":
			target = &subject.OrganizationalUnit
		case "country":
			target = &subject.Country
		case "province":
			target = &subject.Province
		case "locality":
			target = &subject.Locality
		default:
			return CertSubject{}, conf.UnknownSetting(path, c.NamePos, c.Name, known)
		}
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return CertSubject{}, err
		}
		*target = s
	}
	return subject, nil
}

func emitCertSubjectBlock(subject CertSubject) *conf.Block {
	type field struct {
		name  string
		value string
	}
	fields := []field{
		{"common_name", subject.CommonName},
		{"organization", subject.Organization},
		{"organizational_unit", subject.OrganizationalUnit},
		{"country", subject.Country},
		{"province", subject.Province},
		{"locality", subject.Locality},
	}
	sb := &conf.Block{Name: "subject"}
	for _, f := range fields {
		if f.value != "" {
			sb.Body = append(sb.Body, conf.CallStmt(f.name, f.value))
		}
	}
	if len(sb.Body) == 0 {
		return nil
	}
	return sb
}

func emitCertsBlock(m Manifest) *conf.Block {
	if len(m.Certs) == 0 {
		return nil
	}
	names := make([]string, 0, len(m.Certs))
	for name := range m.Certs {
		names = append(names, name)
	}
	sort.Strings(names)
	cb := &conf.Block{Name: "certs"}
	for _, name := range names {
		entry := m.Certs[name]
		eb := &conf.Block{Name: name}
		if entry.External {
			eb.Body = append(eb.Body, conf.CallStmtBool("external", true))
		} else {
			eb.Body = append(eb.Body, conf.CallStmtBool("pkcs8", entry.PKCS8))
			eb.Body = append(eb.Body, conf.CallStmtBool("one", entry.One))
			if subject := emitCertSubjectBlock(entry.Subject); subject != nil {
				eb.Body = append(eb.Body, subject)
			}
		}
		if entry.PKCS12 {
			eb.Body = append(eb.Body, conf.CallStmtBool("pkcs12", true))
		}
		if entry.JKS {
			eb.Body = append(eb.Body, conf.CallStmtBool("jks", true))
		}
		if entry.KeystoreSecret != "" {
			eb.Body = append(eb.Body, conf.CallStmt("keystore_secret", entry.KeystoreSecret))
		}
		if entry.KeystoreAlias != "" {
			eb.Body = append(eb.Body, conf.CallStmt("keystore_alias", entry.KeystoreAlias))
		}
		cb.Body = append(cb.Body, eb)
	}
	return cb
}
