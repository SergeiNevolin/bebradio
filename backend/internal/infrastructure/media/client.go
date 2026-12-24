package media

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *Client) Search(source, query string, limit int) ([]map[string]any, error) {
	if source == "" {
		source = "youtube"
	}
	payload, err := json.Marshal(map[string]any{"source": source, "query": query, "limit": limit})
	if err != nil {
		return nil, err
	}
	resp, err := c.request("POST", "/v1/search", string(payload), 35)
	if err != nil {
		return nil, err
	}
	var result []map[string]any
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) Resolve(url string) (map[string]any, error) {
	body := fmt.Sprintf(`{"url":"%s"}`, url)
	resp, err := c.request("POST", "/v1/resolve", body, 75)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, err
	}
	if _, ok := result["media_id"]; !ok {
		return nil, fmt.Errorf("no media_id in response")
	}
	return result, nil
}

func (c *Client) Download(sourceURL, mediaID string) (map[string]any, error) {
	body := fmt.Sprintf(`{"url":"%s","media_id":"%s"}`, sourceURL, mediaID)
	resp, err := c.request("POST", "/v1/music/download", body, 150)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) Ensure(items []map[string]any) ([]string, error) {
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("marshal items: %w", err)
	}
	body := fmt.Sprintf(`{"items":%s}`, string(itemsJSON))
	resp, err := c.request("POST", "/v1/music/ensure", body, 150)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, err
	}
	ready, _ := result["ready"].([]any)
	out := make([]string, 0, len(ready))
	for _, r := range ready {
		if s, ok := r.(string); ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (c *Client) Related(sourceURL string, limit int) ([]string, error) {
	body := fmt.Sprintf(`{"source_url":"%s","limit":%d}`, sourceURL, limit)
	resp, err := c.request("POST", "/v1/radio/related", body, 55)
	if err != nil {
		return nil, err
	}
	var result []string
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) MediaCaptions(mediaID, lang string) (map[string]any, error) {
	url := fmt.Sprintf("%s/v1/music/%s/captions", c.baseURL, mediaID)
	if lang != "" {
		url += "?lang=" + lang
	}
	resp, err := c.httpClient.Get(url)
	if err != nil {
		return map[string]any{"lang": "", "auto": false, "cues": []any{}}, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return map[string]any{"lang": "", "auto": false, "cues": []any{}}, nil
	}
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode captions: %w", err)
	}
	return result, nil
}

func (c *Client) Content(mediaID, rangeHeader string) (int64, string, []byte, error) {
	url := fmt.Sprintf("%s/v1/music/%s", c.baseURL, mediaID)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, "", nil, err
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", nil, err
	}
	return int64(resp.StatusCode), resp.Header.Get("Content-Type"), body, nil
}

func (c *Client) UpdateReferences(mediaIDs []string) error {
	ids, _ := json.Marshal(mediaIDs)
	body := fmt.Sprintf(`{"media_ids":%s}`, string(ids))
	_, err := c.request("POST", "/v1/music/references", body, 10)
	return err
}

// UploadTrack streams the file to music-service as multipart/form-data.
// Identity arrives with the data: music-service mints the track id and the
// media id and returns both. The body is piped through in a goroutine so a
// large upload never buffers in memory here; the timeout is generous because
// transcoding starts server-side.
func (c *Client) UploadTrack(filename string, body io.Reader) (map[string]any, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, body); err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.CloseWithError(mw.Close())
	}()

	req, err := http.NewRequest("POST", c.baseURL+"/v1/uploads", pr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("music service unavailable: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("music service error (%d): %s", resp.StatusCode, string(data[:min(len(data), 500)]))
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	if _, ok := result["id"]; !ok {
		return nil, fmt.Errorf("no track id in response")
	}
	if _, ok := result["media_id"]; !ok {
		return nil, fmt.Errorf("no media_id in response")
	}
	return result, nil
}

// UploadTrackCover streams a cover image to music-service as multipart/form-data
// (PUT, replaces any existing cover). Same io.Pipe trick as UploadTrack so the
// image never buffers here.
func (c *Client) UploadTrackCover(mediaID, filename string, body io.Reader) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, body); err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.CloseWithError(mw.Close())
	}()

	req, err := http.NewRequest("PUT", c.baseURL+"/v1/uploads/"+mediaID+"/cover", pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("music service unavailable: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("music service error (%d): %s", resp.StatusCode, string(data[:min(len(data), 500)]))
	}
	return nil
}

func (c *Client) TrackUploadStatus(mediaID string) (map[string]any, error) {
	req, err := http.NewRequest("GET", c.baseURL+"/v1/uploads/"+mediaID+"/status", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("music service unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("track not found on music service")
	}
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("music service error (%d): %s", resp.StatusCode, string(data[:min(len(data), 500)]))
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) DeleteTrack(mediaID string) error {
	req, err := http.NewRequest("DELETE", c.baseURL+"/v1/uploads/"+mediaID, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("music service unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		data, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("music service error (%d): %s", resp.StatusCode, string(data[:min(len(data), 500)]))
	}
	return nil
}

func (c *Client) request(method, path, body string, timeoutSec int) ([]byte, error) {
	url := c.baseURL + path
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{
		Timeout: time.Duration(timeoutSec) * time.Second,
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("music service unavailable: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("music service error: %s", string(data[:min(len(data), 500)]))
	}
	return data, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
