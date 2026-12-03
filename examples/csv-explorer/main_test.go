package main

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCSVExplorerFilterAndMultipartUpload(t *testing.T) {
	a, err := buildApp(false)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer a.Close()

	// 1. Browserless filter test via TestKit.
	ts, err := a.NewTestSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := ts.SetInput(context.Background(), "category", "Cloud")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Fragments["csv_table"], "Enterprise Cluster") ||
		strings.Contains(res.Fragments["csv_table"], "Audit Vault") {
		t.Fatalf("category filter failed: %s", res.Fragments["csv_table"])
	}

	// 2. Multipart CSV upload via /_pulse/action/upload_csv.
	h := a.Handler()
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	cookie := initRec.Result().Cookies()[0]

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("csv_file", "q2.csv")
	_, _ = fw.Write([]byte("date,region,category,product,amount,units\n2026-05-01,Kenya,Cloud,Custom Plan,42000,12\n"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/_pulse/action/upload_csv", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Custom Plan") || !strings.Contains(rec.Body.String(), "Loaded 1 rows") {
		t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
	}
}
