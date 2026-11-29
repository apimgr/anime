package securitydata

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const trivyLayerMediaType = "application/vnd.aquasec.trivy.db.layer.v1.tar+gzip"
const maxTrivyLayerBytes = 1 << 30

type registryManifest struct {
	SchemaVersion int `json:"schemaVersion"`
	Layers        []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"layers"`
}
type trivyMetadata struct {
	NextUpdate time.Time `json:"NextUpdate"`
}
type registryChallenge struct{ Realm, Service, Scope string }

// UpdateTrivy pulls the configured OCI database artifact and atomically replaces its data directory.
func UpdateTrivy(ctx context.Context, directory, source string, client *http.Client, now time.Time) error {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(request *http.Request, previous []*http.Request) error {
			if len(previous) >= 5 || request.URL.Scheme != "https" || request.URL.User != nil {
				return errors.New("unsafe Trivy registry redirect")
			}
			return nil
		}}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if data, err := os.ReadFile(filepath.Join(directory, "metadata.json")); err == nil {
		var metadata trivyMetadata
		if json.Unmarshal(data, &metadata) == nil && now.Before(metadata.NextUpdate) {
			return nil
		}
	}
	host, repository, reference, err := parseOCIReference(source)
	if err != nil {
		return err
	}
	baseURL := "https://" + host + "/v2/" + repository
	manifestURL := baseURL + "/manifests/" + url.PathEscape(reference)
	manifestBytes, err := registryGETLimit(ctx, client, manifestURL, "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json", 4<<20)
	if err != nil {
		return err
	}
	var manifest registryManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fmt.Errorf("parse trivy OCI manifest: %w", err)
	}
	if manifest.SchemaVersion != 2 {
		return fmt.Errorf("unsupported trivy OCI schema version %d", manifest.SchemaVersion)
	}
	digest := ""
	for _, layer := range manifest.Layers {
		if layer.MediaType == trivyLayerMediaType {
			digest = layer.Digest
			if layer.Size > maxTrivyLayerBytes {
				return errors.New("trivy database layer exceeds size limit")
			}
			break
		}
	}
	if digest == "" {
		return errors.New("trivy OCI manifest has no vulnerability database layer")
	}
	layer, err := registryGET(ctx, client, baseURL+"/blobs/"+url.PathEscape(digest), "application/octet-stream")
	if err != nil {
		return err
	}
	if len(layer) == 0 || len(layer) > maxTrivyLayerBytes {
		return errors.New("trivy database layer is empty or exceeds size limit")
	}
	if strings.HasPrefix(digest, "sha256:") {
		sum := sha256.Sum256(layer)
		if hex.EncodeToString(sum[:]) != strings.TrimPrefix(digest, "sha256:") {
			return errors.New("trivy database layer digest mismatch")
		}
	} else {
		return errors.New("unsupported trivy database layer digest")
	}
	files, err := extractTrivyLayer(layer)
	if err != nil {
		return err
	}
	var metadata trivyMetadata
	if err := json.Unmarshal(files["metadata.json"], &metadata); err != nil {
		return fmt.Errorf("validate trivy metadata: %w", err)
	}
	if len(files["trivy.db"]) == 0 || metadata.NextUpdate.IsZero() {
		return errors.New("trivy database layer is missing valid database metadata")
	}
	return atomicDataDirectory(directory, files, now.UTC())
}

func parseOCIReference(value string) (host, repository, reference string, err error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "https://")
	if strings.Contains(value, "://") {
		return "", "", "", errors.New("trivy source must be an OCI registry reference")
	}
	parts := strings.SplitN(value, "/", 2)
	if len(parts) != 2 || parts[0] == "" {
		return "", "", "", errors.New("trivy source must include registry and repository")
	}
	host = strings.ToLower(parts[0])
	repository = parts[1]
	if strings.ContainsAny(host, "@?#") || strings.ContainsAny(repository, "?#") {
		return "", "", "", errors.New("invalid Trivy OCI reference")
	}
	lastSlash := strings.LastIndex(repository, "/")
	colon := strings.LastIndex(repository, ":")
	if colon > lastSlash {
		reference = repository[colon+1:]
		repository = repository[:colon]
	} else {
		reference = "latest"
	}
	if repository == "" || reference == "" {
		return "", "", "", errors.New("invalid Trivy OCI reference")
	}
	return host, repository, reference, nil
}

func registryGET(ctx context.Context, client *http.Client, address, accept string) ([]byte, error) {
	return registryGETLimit(ctx, client, address, accept, maxTrivyLayerBytes)
}

func registryGETLimit(ctx context.Context, client *http.Client, address, accept string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized {
		challenge := parseBearerChallenge(response.Header.Get("WWW-Authenticate"))
		_ = response.Body.Close()
		if challenge.Realm == "" {
			return nil, errors.New("trivy registry authentication challenge is unsupported")
		}
		token, err := fetchRegistryToken(ctx, client, challenge)
		if err != nil {
			return nil, err
		}
		request, err = http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", accept)
		request.Header.Set("Authorization", "Bearer "+token)
		response, err = client.Do(request)
		if err != nil {
			return nil, err
		}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("trivy registry returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("trivy registry response exceeds size limit")
	}
	return body, nil
}

func parseBearerChallenge(value string) registryChallenge {
	var result registryChallenge
	if !strings.HasPrefix(strings.ToLower(value), "bearer ") {
		return result
	}
	for _, part := range strings.Split(value[len("Bearer "):], ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		value = strings.Trim(value, "\" ")
		switch strings.ToLower(key) {
		case "realm":
			result.Realm = value
		case "service":
			result.Service = value
		case "scope":
			result.Scope = value
		}
	}
	return result
}

func fetchRegistryToken(ctx context.Context, client *http.Client, challenge registryChallenge) (string, error) {
	parsed, err := url.Parse(challenge.Realm)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return "", errors.New("registry token realm must use HTTPS")
	}
	query := parsed.Query()
	if challenge.Service != "" {
		query.Set("service", challenge.Service)
	}
	if challenge.Scope != "" {
		query.Set("scope", challenge.Scope)
	}
	parsed.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry token service returned HTTP %d", response.StatusCode)
	}
	var token struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&token); err != nil {
		return "", err
	}
	if token.Token == "" {
		token.Token = token.AccessToken
	}
	if token.Token == "" {
		return "", errors.New("registry token response was empty")
	}
	return token.Token, nil
}

func extractTrivyLayer(contents []byte) (map[string][]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(contents))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	archive := tar.NewReader(reader)
	files := map[string][]byte{}
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := filepath.Clean(header.Name)
		if name != "trivy.db" && name != "metadata.json" {
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > maxTrivyLayerBytes {
			return nil, errors.New("invalid file in Trivy database layer")
		}
		if _, duplicate := files[name]; duplicate {
			return nil, fmt.Errorf("duplicate %s in Trivy database layer", name)
		}
		data, err := io.ReadAll(io.LimitReader(archive, header.Size+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != header.Size {
			return nil, errors.New("truncated trivy database layer")
		}
		files[name] = data
	}
	if len(files) != 2 {
		return nil, errors.New("trivy database layer must include trivy.db and metadata.json")
	}
	return files, nil
}
