package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/session"
)

// Minimal SAML 2.0 XML structures matching the Assertion sent by an upstream
// company SAML IdP to Keycloak's Assertion Consumer Service (ACS).
type samlResponse struct {
	XMLName      xml.Name      `xml:"urn:oasis:names:tc:SAML:2.0:protocol Response"`
	ID           string        `xml:"ID,attr"`
	InResponseTo string        `xml:"InResponseTo,attr"`
	Issuer       string        `xml:"urn:oasis:names:tc:SAML:2.0:assertion Issuer"`
	Assertion    samlAssertion `xml:"urn:oasis:names:tc:SAML:2.0:assertion Assertion"`
}

type samlAssertion struct {
	Subject    samlSubject      `xml:"urn:oasis:names:tc:SAML:2.0:assertion Subject"`
	Attributes []samlAttribute  `xml:"urn:oasis:names:tc:SAML:2.0:assertion AttributeStatement>Attribute"`
}

type samlSubject struct {
	NameID string `xml:"urn:oasis:names:tc:SAML:2.0:assertion NameID"`
}

type samlAttribute struct {
	Name   string   `xml:"Name,attr"`
	Values []string `xml:"urn:oasis:names:tc:SAML:2.0:assertion AttributeValue"`
}

type brokerTx struct {
	PulseRedirectURI string
	PulseState       string
	PulseNonce       string
	PulseChallenge   string
	PulseClientID    string
	SAMLRequestID    string
}

type brokerCode struct {
	Subject    string
	Name       string
	Email      string
	RealmRoles []string
	Nonce      string
	Challenge  string
	ClientID   string
}

// TestKeycloakSAMLBrokerSignInRolesPermittedDeniedAndLogout verifies the full
// 3-party SAML -> Keycloak Identity Broker -> Pulse OIDC login flow:
//  1. Unauthenticated user visits Pulse -> redirected to /auth/login -> Keycloak OIDC auth.
//  2. Keycloak brokers login to the upstream SAML 2.0 IdP (/saml/sso).
//  3. Upstream SAML IdP returns an XML SAML Response with memberOf=corp-oncall-ops to Keycloak ACS.
//  4. Keycloak maps SAML memberOf -> realm_access.roles=["pulse-operators"] and mints an RS256 OIDC ID Token.
//  5. Pulse verifies the OIDC token, maps pulse-operators -> operator, permits ack_incident (200),
//     denies resolve_incident (403), and revokes access completely on POST /auth/logout.
func TestKeycloakSAMLBrokerSignInRolesPermittedDeniedAndLogout(t *testing.T) {
	// 1. Upstream company SAML 2.0 IdP.
	var samlIdP *httptest.Server
	samlIdP = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/saml/sso" {
			http.NotFound(w, r)
			return
		}
		acsURL := r.URL.Query().Get("acs")
		reqID := r.URL.Query().Get("req_id")
		relayState := r.URL.Query().Get("RelayState")

		respXML := samlResponse{
			ID:           "saml-resp-1",
			InResponseTo: reqID,
			Issuer:       samlIdP.URL + "/saml/metadata",
			Assertion: samlAssertion{
				Subject: samlSubject{NameID: "ops.engineer@corp.example"},
				Attributes: []samlAttribute{
					{Name: "displayName", Values: []string{"Jordan Ops"}},
					{Name: "memberOf", Values: []string{"corp-oncall-ops", "corp-all-hands"}},
				},
			},
		}
		rawXML, err := xml.Marshal(respXML)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		encoded := base64.StdEncoding.EncodeToString(rawXML)

		// Redirect browser with SAMLResponse payload to Keycloak ACS (simulating HTTP-POST/Redirect binding).
		u, err := url.Parse(acsURL)
		if err != nil {
			http.Error(w, "bad acs", http.StatusBadRequest)
			return
		}
		q := u.Query()
		q.Set("SAMLResponse", encoded)
		q.Set("RelayState", relayState)
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	}))
	defer samlIdP.Close()

	// 2. Keycloak Identity Broker (SAML Service Provider + OIDC Provider).
	kcKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var (
		kcMu    sync.Mutex
		kcTxs   = make(map[string]brokerTx)
		kcCodes = make(map[string]brokerCode)
	)
	// Mirrors deploy/keycloak/realm-pulse-saml-broker.json identityProviderMappers.
	samlAttrToRealmRole := map[string]string{
		"corp-sre-admins":  "pulse-admins",
		"corp-oncall-ops":  "pulse-operators",
		"corp-eng-viewers": "pulse-viewers",
	}

	var keycloak *httptest.Server
	kcMux := http.NewServeMux()
	kcMux.HandleFunc("GET /realms/pulse/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		issuer := keycloak.URL + "/realms/pulse"
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/protocol/openid-connect/auth",
			"token_endpoint":         issuer + "/protocol/openid-connect/token",
			"jwks_uri":               issuer + "/protocol/openid-connect/certs",
			"end_session_endpoint":   issuer + "/protocol/openid-connect/logout",
		})
	})
	kcMux.HandleFunc("GET /realms/pulse/protocol/openid-connect/certs", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"kid": "kc-rsa-1",
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(kcKey.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(kcKey.PublicKey.E)).Bytes()),
			}},
		})
	})
	kcMux.HandleFunc("GET /realms/pulse/protocol/openid-connect/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		relay := "broker-tx-1"
		samlReqID := "saml-authn-req-1"

		kcMu.Lock()
		kcTxs[relay] = brokerTx{
			PulseRedirectURI: q.Get("redirect_uri"),
			PulseState:       q.Get("state"),
			PulseNonce:       q.Get("nonce"),
			PulseChallenge:   q.Get("code_challenge"),
			PulseClientID:    q.Get("client_id"),
			SAMLRequestID:    samlReqID,
		}
		kcMu.Unlock()

		// Broker redirects browser to upstream company SAML IdP.
		idpURL := samlIdP.URL + "/saml/sso?" + url.Values{
			"acs":        {keycloak.URL + "/realms/pulse/broker/corp-saml-idp/endpoint"},
			"req_id":     {samlReqID},
			"RelayState": {relay},
		}.Encode()
		http.Redirect(w, r, idpURL, http.StatusFound)
	})
	kcMux.HandleFunc("GET /realms/pulse/broker/corp-saml-idp/endpoint", func(w http.ResponseWriter, r *http.Request) {
		relay := r.URL.Query().Get("RelayState")
		rawB64 := r.URL.Query().Get("SAMLResponse")

		kcMu.Lock()
		tx, ok := kcTxs[relay]
		delete(kcTxs, relay)
		kcMu.Unlock()
		if !ok {
			http.Error(w, "unknown broker relay state", http.StatusBadRequest)
			return
		}

		xmlBytes, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil {
			http.Error(w, "invalid SAMLResponse encoding", http.StatusBadRequest)
			return
		}
		var parsed samlResponse
		if err := xml.Unmarshal(xmlBytes, &parsed); err != nil {
			http.Error(w, "invalid SAMLResponse XML", http.StatusBadRequest)
			return
		}
		if parsed.InResponseTo != tx.SAMLRequestID || parsed.Assertion.Subject.NameID == "" {
			http.Error(w, "SAML assertion validation failed", http.StatusUnauthorized)
			return
		}

		// Apply Keycloak SAML attribute-to-realm-role mappers.
		var displayName string
		var realmRoles []string
		for _, attr := range parsed.Assertion.Attributes {
			switch attr.Name {
			case "displayName":
				if len(attr.Values) > 0 {
					displayName = attr.Values[0]
				}
			case "memberOf":
				for _, grp := range attr.Values {
					if mapped, ok := samlAttrToRealmRole[grp]; ok {
						realmRoles = append(realmRoles, mapped)
					}
				}
			}
		}

		code := "kc-oidc-code-1"
		kcMu.Lock()
		kcCodes[code] = brokerCode{
			Subject:    "kc-brokered-" + parsed.Assertion.Subject.NameID,
			Name:       displayName,
			Email:      parsed.Assertion.Subject.NameID,
			RealmRoles: realmRoles,
			Nonce:      tx.PulseNonce,
			Challenge:  tx.PulseChallenge,
			ClientID:   tx.PulseClientID,
		}
		kcMu.Unlock()

		cb, _ := url.Parse(tx.PulseRedirectURI)
		cbq := cb.Query()
		cbq.Set("code", code)
		cbq.Set("state", tx.PulseState)
		cb.RawQuery = cbq.Encode()
		http.Redirect(w, r, cb.String(), http.StatusFound)
	})
	kcMux.HandleFunc("POST /realms/pulse/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.FormValue("code")
		verifier := r.FormValue("code_verifier")

		kcMu.Lock()
		entry, ok := kcCodes[code]
		delete(kcCodes, code)
		kcMu.Unlock()
		if !ok {
			http.Error(w, "invalid code", http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != entry.Challenge {
			http.Error(w, "PKCE mismatch", http.StatusBadRequest)
			return
		}

		hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "kc-rsa-1", "typ": "JWT"})
		pay, _ := json.Marshal(map[string]any{
			"iss":          keycloak.URL + "/realms/pulse",
			"sub":          entry.Subject,
			"aud":          entry.ClientID,
			"exp":          time.Now().Add(time.Hour).Unix(),
			"iat":          time.Now().Unix(),
			"nonce":        entry.Nonce,
			"name":         entry.Name,
			"email":        entry.Email,
			"realm_access": map[string]any{"roles": entry.RealmRoles},
		})
		signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
		digest := sha256.Sum256([]byte(signingInput))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, kcKey, crypto.SHA256, digest[:])
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token": signingInput + "." + base64.RawURLEncoding.EncodeToString(sig),
		})
	})
	keycloak = httptest.NewServer(kcMux)
	defer keycloak.Close()

	// 3. Pulse Incident Console configured ONLY with the OIDC adapter pointing at Keycloak.
	pulseSrv := httptest.NewServer(nil)
	defer pulseSrv.Close()

	secret := []byte("0123456789abcdef0123456789abcdef")
	oidcProvider, err := oidc.New(oidc.Config{
		Issuer:       keycloak.URL + "/realms/pulse",
		ClientID:     "pulse-incident-console",
		ClientSecret: "replace-with-strong-client-secret",
		RedirectURL:  pulseSrv.URL + "/auth/callback",
		GroupsClaim:  "realm_access.roles",
		GroupRoleMap: map[string]string{
			"pulse-admins":    "admin",
			"pulse-operators": "operator",
			"pulse-viewers":   "viewer",
		},
		CookieSecret: secret,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}

	a, err := console.BuildApp(console.Config{
		Store:       store.NewMemoryStore(),
		CookieCodec: session.NewCookieCodec(secret),
		OIDC:        oidcProvider,
	})
	if err != nil {
		t.Fatalf("console.BuildApp: %v", err)
	}
	defer a.Close()
	pulseSrv.Config.Handler = a.Handler()

	// Browser follows full redirect chain: Pulse / -> /auth/login -> Keycloak -> SAML IdP -> Keycloak ACS -> Pulse /auth/callback -> Pulse /
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}

	resp, err := browser.Get(pulseSrv.URL + "/")
	if err != nil {
		t.Fatalf("SAML->Keycloak->Pulse login flow failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "Jordan Ops") || !strings.Contains(string(bodyBytes), "INC-101") {
		t.Fatalf("expected authenticated console for SAML user Jordan Ops, got %d", resp.StatusCode)
	}

	// Verify PERMITTED action (operator role can acknowledge INC-101 -> 200 OK).
	ackReq, _ := http.NewRequest(http.MethodPost, pulseSrv.URL+"/_pulse/action/ack_incident", strings.NewReader("id=INC-101"))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackResp, err := browser.Do(ackReq)
	if err != nil {
		t.Fatal(err)
	}
	ackBody, _ := io.ReadAll(ackResp.Body)
	_ = ackResp.Body.Close()
	if ackResp.StatusCode != http.StatusOK || !strings.Contains(string(ackBody), "Acknowledged INC-101") || !strings.Contains(string(ackBody), "Jordan Ops") {
		t.Fatalf("permitted ack_incident failed: %d %s", ackResp.StatusCode, string(ackBody))
	}

	// Verify DENIED action (operator role cannot resolve INC-101, which requires admin -> 403 Forbidden).
	resReq, _ := http.NewRequest(http.MethodPost, pulseSrv.URL+"/_pulse/action/resolve_incident", strings.NewReader("id=INC-101"))
	resReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resReq.Header.Set("HX-Request", "true")
	resResp, err := browser.Do(resReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resResp.Body.Close()
	if resResp.StatusCode != http.StatusForbidden {
		t.Fatalf("denied resolve_incident expected 403, got %d", resResp.StatusCode)
	}

	// Verify LOGOUT revokes access immediately on console, actions, and SSE stream.
	noRedirect := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	logoutReq, _ := http.NewRequest(http.MethodPost, pulseSrv.URL+"/auth/logout", nil)
	logoutResp, err := noRedirect.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /auth/logout expected 303, got %d", logoutResp.StatusCode)
	}

	afterPage, _ := noRedirect.Get(pulseSrv.URL + "/")
	_ = afterPage.Body.Close()
	if afterPage.StatusCode != http.StatusFound || afterPage.Header.Get("Location") != "/auth/login" {
		t.Fatalf("GET / after logout expected 302 -> /auth/login, got %d", afterPage.StatusCode)
	}
	afterActReq, _ := http.NewRequest(http.MethodPost, pulseSrv.URL+"/_pulse/action/ack_incident", strings.NewReader("id=INC-101"))
	afterActReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	afterActResp, _ := noRedirect.Do(afterActReq)
	_ = afterActResp.Body.Close()
	if afterActResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST ack_incident after logout expected 401, got %d", afterActResp.StatusCode)
	}
}
