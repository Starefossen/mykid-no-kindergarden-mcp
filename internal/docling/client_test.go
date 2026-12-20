package docling

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConvertPDF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if !strings.HasPrefix(r.URL.Path, "/v1/convert/file") {
			t.Errorf("expected /v1/convert/file, got %s", r.URL.Path)
		}
		if !strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Errorf("expected multipart/form-data content type, got %s", r.Header.Get("Content-Type"))
		}

		if err := r.ParseMultipartForm(10 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		if r.FormValue("do_ocr") != "false" {
			t.Errorf("expected do_ocr=false, got %s", r.FormValue("do_ocr"))
		}
		if r.FormValue("from_formats") != "pdf" {
			t.Errorf("expected from_formats=pdf, got %s", r.FormValue("from_formats"))
		}
		if r.FormValue("to_formats") != "md" {
			t.Errorf("expected to_formats=md, got %s", r.FormValue("to_formats"))
		}

		file, header, err := r.FormFile("files")
		if err != nil {
			t.Fatalf("get form file: %v", err)
		}
		defer file.Close()
		if header.Filename != "test.pdf" {
			t.Errorf("expected filename test.pdf, got %s", header.Filename)
		}

		resp := convertResponse{}
		resp.Document.MdContent = "# Hello World\n\nThis is a test."
		resp.Status = "success"
		resp.ProcessingTime = 1.5

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := New(server.URL)
	result, err := client.ConvertPDF(context.Background(), []byte("fake-pdf-data"), "test.pdf")
	if err != nil {
		t.Fatalf("ConvertPDF: %v", err)
	}
	if result != "# Hello World\n\nThis is a test." {
		t.Errorf("unexpected result: %q", result)
	}
}

func TestConvertPDFToText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		if r.FormValue("to_formats") != "text" {
			t.Errorf("expected to_formats=text, got %s", r.FormValue("to_formats"))
		}

		resp := convertResponse{}
		resp.Document.TextContent = "Hello World\n\nThis is a test."
		resp.Status = "success"
		resp.ProcessingTime = 1.2

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := New(server.URL)
	result, err := client.ConvertPDFToText(context.Background(), []byte("fake-pdf-data"), "test.pdf")
	if err != nil {
		t.Fatalf("ConvertPDFToText: %v", err)
	}
	if result != "Hello World\n\nThis is a test." {
		t.Errorf("unexpected result: %q", result)
	}
}

func TestConvertPDFWithLayout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}

		// Should request both md and json formats
		formats := r.Form["to_formats"]
		if len(formats) != 2 || formats[0] != "md" || formats[1] != "json" {
			t.Errorf("expected to_formats=[md, json], got %v", formats)
		}

		jsonContent := `{"texts":[{"text":"Mandag","label":"text","prov":[{"page_no":1,"bbox":{"l":82.3,"r":140.0,"t":400.0,"b":392.4}}]},{"text":"Norsk","label":"text","prov":[{"page_no":1,"bbox":{"l":91.7,"r":130.0,"t":280.0,"b":274.4}}]}]}`

		resp := convertResponse{}
		resp.Document.MdContent = "# Schedule\n\n![Image](picture.png)"
		resp.Document.JSONContent = json.RawMessage(jsonContent)
		resp.Status = "success"
		resp.ProcessingTime = 2.1

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := New(server.URL)
	result, err := client.ConvertPDFWithLayout(context.Background(), []byte("fake-pdf-data"), "test.pdf")
	if err != nil {
		t.Fatalf("ConvertPDFWithLayout: %v", err)
	}
	if !strings.Contains(result.Markdown, "Schedule") {
		t.Errorf("expected markdown to contain 'Schedule', got: %q", result.Markdown)
	}
	if len(result.Texts) != 2 {
		t.Fatalf("expected 2 text elements, got %d", len(result.Texts))
	}
	if result.Texts[0].Text != "Mandag" {
		t.Errorf("expected first text 'Mandag', got %q", result.Texts[0].Text)
	}
	if result.Texts[0].X != 82.3 {
		t.Errorf("expected X=82.3, got %f", result.Texts[0].X)
	}
	if result.Texts[1].Text != "Norsk" {
		t.Errorf("expected second text 'Norsk', got %q", result.Texts[1].Text)
	}
}

func TestConvertPDFError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := convertResponse{}
		resp.Status = "failure"
		resp.Errors = append(resp.Errors, struct {
			ComponentType string `json:"component_type"`
			ModuleName    string `json:"module_name"`
			ErrorMessage  string `json:"error_message"`
		}{
			ComponentType: "pdf_backend",
			ModuleName:    "docling_parse",
			ErrorMessage:  "invalid PDF format",
		})

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := New(server.URL)
	_, err := client.ConvertPDF(context.Background(), []byte("not-a-pdf"), "bad.pdf")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid PDF format") {
		t.Errorf("expected error to contain 'invalid PDF format', got: %v", err)
	}
}

func TestConvertPDFHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal server error"))
	}))
	defer server.Close()

	client := New(server.URL)
	_, err := client.ConvertPDF(context.Background(), []byte("fake-pdf"), "test.pdf")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("expected HTTP 500 error, got: %v", err)
	}
}

func TestConvertPDFRetryOn503(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte("service unavailable"))
			return
		}
		resp := convertResponse{}
		resp.Document.TextContent = "recovered after cold start"
		resp.Status = "success"
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := New(server.URL)
	result, err := client.ConvertPDFToText(context.Background(), []byte("fake-pdf"), "test.pdf")
	if err != nil {
		t.Fatalf("expected success after retry, got: %v", err)
	}
	if result != "recovered after cold start" {
		t.Errorf("unexpected result: %q", result)
	}
	if attempts != 2 {
		t.Errorf("expected 2 attempts, got %d", attempts)
	}
}
