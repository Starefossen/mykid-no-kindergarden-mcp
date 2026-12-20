// Package docling provides a Go client for the docling-serve PDF conversion API.
package docling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
}

// New creates a docling client pointing at the given base URL
// (e.g. "http://docling.docling.svc.cluster.local").
func New(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 180 * time.Second,
		},
	}
}

// convertResponse is the JSON structure returned by docling-serve /v1/convert/file.
type convertResponse struct {
	Document struct {
		Filename      string          `json:"filename"`
		MdContent     string          `json:"md_content"`
		TextContent   string          `json:"text_content"`
		HTMLContent   string          `json:"html_content"`
		DoctagContent string          `json:"doctags_content"`
		JSONContent   json.RawMessage `json:"json_content"`
	} `json:"document"`
	Status         string  `json:"status"`
	ProcessingTime float64 `json:"processing_time"`
	Errors         []struct {
		ComponentType string `json:"component_type"`
		ModuleName    string `json:"module_name"`
		ErrorMessage  string `json:"error_message"`
	} `json:"errors"`
}

// TextElement represents a positioned text block from docling's layout analysis.
type TextElement struct {
	Text  string
	Label string // "text", "section_header", "list_item", etc.
	X     float64
	Y     float64
}

// ConvertResult holds both markdown and positioned text elements.
type ConvertResult struct {
	Markdown string
	Texts    []TextElement
}

// ConvertPDF sends PDF bytes to docling-serve and returns markdown.
func (c *Client) ConvertPDF(ctx context.Context, pdfData []byte, filename string) (string, error) {
	resp, err := c.convertWithRetry(ctx, pdfData, filename, []string{"md"})
	if err != nil {
		return "", err
	}
	return resp.Document.MdContent, nil
}

// ConvertPDFToText sends PDF bytes to docling-serve and returns plain text.
func (c *Client) ConvertPDFToText(ctx context.Context, pdfData []byte, filename string) (string, error) {
	resp, err := c.convertWithRetry(ctx, pdfData, filename, []string{"text"})
	if err != nil {
		return "", err
	}
	return resp.Document.TextContent, nil
}

// ConvertPDFWithLayout sends PDF bytes and returns markdown plus positioned text
// elements from docling's layout analysis. This is useful when the markdown
// output is missing content (e.g., text inside picture-classified regions).
func (c *Client) ConvertPDFWithLayout(ctx context.Context, pdfData []byte, filename string) (*ConvertResult, error) {
	resp, err := c.convertWithRetry(ctx, pdfData, filename, []string{"md", "json"})
	if err != nil {
		return nil, err
	}
	texts, err := parseJSONTexts(resp.Document.JSONContent)
	if err != nil {
		return nil, fmt.Errorf("docling: parse json texts: %w", err)
	}
	return &ConvertResult{Markdown: resp.Document.MdContent, Texts: texts}, nil
}

// jsonDocument is the top-level structure of docling's JSON document output.
type jsonDocument struct {
	Texts []struct {
		Text  string `json:"text"`
		Label string `json:"label"`
		Prov  []struct {
			PageNo int `json:"page_no"`
			BBox   struct {
				L float64 `json:"l"`
				R float64 `json:"r"`
				T float64 `json:"t"`
				B float64 `json:"b"`
			} `json:"bbox"`
		} `json:"prov"`
	} `json:"texts"`
}

func parseJSONTexts(raw json.RawMessage) ([]TextElement, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	// json_content may be a JSON object or a JSON-encoded string
	var data []byte
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		data = []byte(s)
	} else {
		data = raw
	}

	var doc jsonDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	var texts []TextElement
	for _, t := range doc.Texts {
		te := TextElement{Text: t.Text, Label: t.Label}
		if len(t.Prov) > 0 {
			te.X = t.Prov[0].BBox.L
			te.Y = t.Prov[0].BBox.B
		}
		texts = append(texts, te)
	}
	return texts, nil
}

// transientError wraps errors that are worth retrying (connection failures, 502/503).
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

func (c *Client) convertWithRetry(ctx context.Context, pdfData []byte, filename string, formats []string) (*convertResponse, error) {
	result, err := c.doConvert(ctx, pdfData, filename, formats)
	if err == nil {
		return result, nil
	}

	// Retry once on transient errors (Knative cold-start: 503, connection refused)
	te := &transientError{}
	if !errors.As(err, &te) || ctx.Err() != nil {
		return nil, err
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(3 * time.Second):
	}

	return c.doConvert(ctx, pdfData, filename, formats)
}

func (c *Client) doConvert(ctx context.Context, pdfData []byte, filename string, formats []string) (*convertResponse, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("files", filename)
	if err != nil {
		return nil, fmt.Errorf("docling: create form file: %w", err)
	}
	if _, err := part.Write(pdfData); err != nil {
		return nil, fmt.Errorf("docling: write pdf data: %w", err)
	}

	_ = writer.WriteField("from_formats", "pdf")
	for _, f := range formats {
		_ = writer.WriteField("to_formats", f)
	}
	_ = writer.WriteField("do_ocr", "false")
	_ = writer.WriteField("image_export_mode", "placeholder")

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("docling: close multipart: %w", err)
	}

	url := c.baseURL + "/v1/convert/file"
	req, err := http.NewRequestWithContext(ctx, "POST", url, body)
	if err != nil {
		return nil, fmt.Errorf("docling: create request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &transientError{fmt.Errorf("docling: request failed: %w", err)}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("docling: read response: %w", err)
	}

	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		return nil, &transientError{fmt.Errorf("docling: HTTP %d: %s", resp.StatusCode, string(respBody))}
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docling: HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var result convertResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("docling: parse response: %w", err)
	}

	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("docling: conversion error: %s", result.Errors[0].ErrorMessage)
	}

	return &result, nil
}
