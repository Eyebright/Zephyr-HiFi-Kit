package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/artifactmeta"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
)

const (
	importUploadLimit    = 512 << 20
	importSignatureLimit = 1 << 20
	importStageTTL       = 30 * time.Minute
	importStageMax       = 32
)

var (
	errImportTokenInvalid      = errors.New("invalid import token")
	errImportTokenExpired      = errors.New("expired import token")
	errImportSignatureTooLarge = errors.New("import signature too large")
)

type stagedImport struct {
	appID     string
	filename  string
	format    string
	path      string
	sigPath   string
	size      int64
	sha256    string
	expiresAt time.Time
}

func (s *stagedImport) remove() {
	if s.path != "" {
		_ = os.Remove(s.path)
	}
	if s.sigPath != "" {
		_ = os.Remove(s.sigPath)
	}
}

type importUploadAnalysis struct {
	Token               string `json:"token"`
	Filename            string `json:"filename"`
	Size                int64  `json:"size"`
	SHA256              string `json:"sha256"`
	ExpiresAt           int64  `json:"expires_at"`
	SignatureRequired   bool   `json:"signature_required"`
	SignatureProvided   bool   `json:"signature_provided"`
	SignatureAutoSigned bool   `json:"signature_auto_sign"`
	artifactmeta.Metadata
}

type importCommitRequest struct {
	Token           string   `json:"token"`
	Version         string   `json:"version"`
	Arch            string   `json:"arch"`
	Format          string   `json:"format"`
	Lifecycle       string   `json:"lifecycle"`
	Capabilities    []string `json:"capabilities"`
	Units           []string `json:"units"`
	DepsPkgs        []string `json:"deps_pkgs"`
	OccupiesDAC     bool     `json:"occupies_dac"`
	AirPlay2Enabled bool     `json:"airplay2_enabled"`
}

func (a *API) analyzeImportUpload(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("id")
	if _, err := a.cat.GetApp(appID); err != nil {
		fail(w, err)
		return
	}
	select {
	case a.importSem <- struct{}{}:
		defer func() { <-a.importSem }()
	default:
		writeErrorCode(w, http.StatusTooManyRequests, "import_upload_busy", "服务端正在分析其他安装包，请稍后重试")
		return
	}
	if !a.importStageAvailable() {
		writeErrorCode(w, http.StatusTooManyRequests, "import_upload_too_many_pending", "待确认的上传过多，请先完成或等待过期")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, importUploadLimit+importSignatureLimit+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErrorCode(w, http.StatusRequestEntityTooLarge, "import_upload_too_large", "上传内容超过 512 MiB 限制")
		} else {
			writeErr(w, http.StatusBadRequest, "bad_multipart", err.Error(), "")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()

	file, header, err := r.FormFile("artifact")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "missing_artifact", "multipart field 'artifact' required", "")
		return
	}
	defer file.Close()
	filename, err := safeUploadFilename(header.Filename)
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "import_upload_filename_invalid", "安装包文件名无效")
		return
	}

	sig, err := readImportSignature(r)
	if err != nil {
		if errors.Is(err, errImportSignatureTooLarge) {
			writeErrorCode(w, http.StatusBadRequest, "import_upload_signature_too_large", "签名文件超过 1 MiB 限制")
		} else {
			writeErr(w, http.StatusBadRequest, "signature_file_unreadable", err.Error(), "")
		}
		return
	}

	stageDir := filepath.Join(a.cfg.ArtifactsDir, ".imports")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
		return
	}
	a.cleanupStagedImports(stageDir)
	tmp, err := os.CreateTemp(stageDir, "upload-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
		return
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
			_ = os.Remove(tmpName + ".sig")
		}
	}()

	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(file, importUploadLimit+1))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "artifact_rejected", err.Error(), "")
		return
	}
	if size > importUploadLimit {
		writeErrorCode(w, http.StatusRequestEntityTooLarge, "import_upload_too_large", "上传内容超过 512 MiB 限制")
		return
	}
	sigPath := ""
	if len(sig) > 0 {
		sigPath = tmpName + ".sig"
		if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
			writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
			return
		}
	}
	meta, err := artifactmeta.Analyze(appID, filename, tmpName)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "artifact_analysis_failed", err.Error(), "")
		return
	}
	token, err := newImportToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
		return
	}
	stage := &stagedImport{
		appID: appID, filename: filename, format: meta.Format, path: tmpName, sigPath: sigPath,
		size: size, sha256: hex.EncodeToString(h.Sum(nil)), expiresAt: time.Now().Add(importStageTTL),
	}
	if err := os.Chtimes(tmpName, stage.expiresAt.Add(-importStageTTL), stage.expiresAt.Add(-importStageTTL)); err != nil {
		writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
		return
	}
	if err := a.addStagedImport(token, stage); err != nil {
		writeErrorCode(w, http.StatusTooManyRequests, "import_upload_too_many_pending", "待确认的上传过多，请先完成或等待过期")
		return
	}
	keep = true
	writeJSON(w, http.StatusOK, importUploadAnalysis{
		Token: token, Filename: filename, Size: size, SHA256: stage.sha256,
		ExpiresAt: stage.expiresAt.Unix(), SignatureRequired: a.cfg.SignatureMode == "enforce",
		SignatureProvided: len(sig) > 0, SignatureAutoSigned: a.repo.AutoSign(), Metadata: meta,
	})
}

func (a *API) commitImportUpload(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("id")
	if _, err := a.cat.GetApp(appID); err != nil {
		fail(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, importSignatureLimit+(2<<20))
	var req importCommitRequest
	var sig []byte
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		if err := r.ParseMultipartForm(64 << 10); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_multipart", err.Error(), "")
			return
		}
		defer r.MultipartForm.RemoveAll()
		if err := jsonUnmarshalString(r.FormValue("meta"), &req); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_meta", err.Error(), "")
			return
		}
		var err error
		sig, err = readImportSignature(r)
		if err != nil {
			if errors.Is(err, errImportSignatureTooLarge) {
				writeErrorCode(w, http.StatusBadRequest, "import_upload_signature_too_large", "签名文件超过 1 MiB 限制")
			} else {
				writeErr(w, http.StatusBadRequest, "signature_file_unreadable", err.Error(), "")
			}
			return
		}
	} else if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if !validImportCommit(req.Token, req.Version, req.Arch, req.Format, req.Lifecycle, req.Units, req.DepsPkgs) {
		writeErrorCode(w, http.StatusBadRequest, "artifact_metadata_invalid", "版本、架构、格式、systemd 单元或依赖元数据无效")
		return
	}
	stage, err := a.takeStagedImport(req.Token, appID)
	if err != nil {
		if errors.Is(err, errImportTokenExpired) {
			writeErrorCode(w, http.StatusGone, "import_upload_expired", "上传暂存已过期，请重新选择安装包")
		} else {
			writeErrorCode(w, http.StatusBadRequest, "import_upload_token_invalid", "上传暂存令牌无效或已使用")
		}
		return
	}
	keepStage := false
	defer func() {
		if !keepStage {
			stage.remove()
		}
	}()
	if req.Format != stage.format {
		keepStage = a.restoreStagedImport(req.Token, stage)
		writeErrorCode(w, http.StatusBadRequest, "artifact_metadata_invalid", "安装包格式必须与上传分析结果一致")
		return
	}
	if _, err := a.cat.GetVersion(appID, req.Version, req.Arch); err == nil {
		keepStage = a.restoreStagedImport(req.Token, stage)
		writeErrorCode(w, http.StatusConflict, "artifact_version_exists", "相同版本与架构的软件包已存在，不能覆盖")
		return
	} else if !errors.Is(err, catalog.ErrNotFound) {
		keepStage = a.restoreStagedImport(req.Token, stage)
		fail(w, err)
		return
	}
	if len(sig) > 0 {
		stage.sigPath = stage.path + ".sig"
		if err := os.WriteFile(stage.sigPath, sig, 0o600); err != nil {
			keepStage = a.restoreStagedImport(req.Token, stage)
			writeErr(w, http.StatusInternalServerError, "import_stage_unavailable", err.Error(), "")
			return
		}
	}

	f, err := os.Open(stage.path)
	if err != nil {
		keepStage = a.restoreStagedImport(req.Token, stage)
		writeErr(w, http.StatusBadRequest, "artifact_rejected", err.Error(), "")
		return
	}
	defer f.Close()
	if stage.sigPath != "" {
		sig, err = os.ReadFile(stage.sigPath)
		if err != nil {
			keepStage = a.restoreStagedImport(req.Token, stage)
			writeErr(w, http.StatusBadRequest, "signature_file_unreadable", err.Error(), "")
			return
		}
	}
	res, err := a.repo.Put(appID, req.Version, req.Arch, stage.filename, f, sig)
	if err != nil {
		keepStage = a.restoreStagedImport(req.Token, stage)
		writeErr(w, http.StatusBadRequest, "artifact_rejected", err.Error(), "")
		return
	}
	v := domain.AppVersion{
		AppID: appID, Version: req.Version, Arch: req.Arch, Format: req.Format,
		Lifecycle: req.Lifecycle, Capabilities: req.Capabilities, Units: req.Units, DepsPkgs: req.DepsPkgs,
		OccupiesDAC: req.OccupiesDAC, AirPlay2Enabled: req.AirPlay2Enabled,
		SHA256: res.SHA256, Size: res.Size, ArtifactPath: res.RelPath, Signed: res.Signed,
	}
	if res.SigPath != "" {
		v.Signature = res.SigPath
	}
	v, err = a.cat.AddVersion(v)
	if err != nil {
		a.discardArtifact(res.RelPath, res.SigPath)
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func readImportSignature(r *http.Request) ([]byte, error) {
	file, _, err := r.FormFile("signature")
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sig, err := io.ReadAll(io.LimitReader(file, importSignatureLimit+1))
	if err != nil {
		return nil, err
	}
	if len(sig) > importSignatureLimit {
		return nil, errImportSignatureTooLarge
	}
	return sig, nil
}

func safeUploadFilename(name string) (string, error) {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsRune(name, 0) {
		return "", errors.New("invalid filename")
	}
	return name, nil
}

func newImportToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (a *API) importStageAvailable() bool {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	now := time.Now()
	for token, stage := range a.imports {
		if !now.Before(stage.expiresAt) {
			delete(a.imports, token)
			stage.remove()
		}
	}
	return len(a.imports) < importStageMax
}

func (a *API) addStagedImport(token string, stage *stagedImport) error {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if a.imports == nil {
		a.imports = map[string]*stagedImport{}
	}
	now := time.Now()
	for existingToken, existing := range a.imports {
		if !now.Before(existing.expiresAt) {
			delete(a.imports, existingToken)
			existing.remove()
		}
	}
	if len(a.imports) >= importStageMax {
		return errors.New("too many pending imports")
	}
	a.imports[token] = stage
	return nil
}

func (a *API) takeStagedImport(token, appID string) (*stagedImport, error) {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	stage := a.imports[token]
	if stage == nil || stage.appID != appID {
		return nil, errImportTokenInvalid
	}
	delete(a.imports, token)
	if !time.Now().Before(stage.expiresAt) {
		stage.remove()
		return nil, errImportTokenExpired
	}
	now := time.Now()
	if err := os.Chtimes(stage.path, now, now); err != nil {
		stage.remove()
		return nil, errImportTokenInvalid
	}
	if stage.sigPath != "" {
		if err := os.Chtimes(stage.sigPath, now, now); err != nil {
			stage.remove()
			return nil, errImportTokenInvalid
		}
	}
	return stage, nil
}

func (a *API) restoreStagedImport(token string, stage *stagedImport) bool {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if a.imports == nil {
		a.imports = map[string]*stagedImport{}
	}
	if _, exists := a.imports[token]; exists || len(a.imports) >= importStageMax || !time.Now().Before(stage.expiresAt) {
		return false
	}
	a.imports[token] = stage
	return true
}

func (a *API) cleanupStagedImports(dir string) {
	active := map[string]struct{}{}
	a.importMu.Lock()
	now := time.Now()
	for token, stage := range a.imports {
		if now.Before(stage.expiresAt) {
			active[stage.path] = struct{}{}
			if stage.sigPath != "" {
				active[stage.sigPath] = struct{}{}
			}
		} else {
			delete(a.imports, token)
			stage.remove()
		}
	}
	a.importMu.Unlock()
	cleanupImportFiles(dir, active)
}

func cleanupImportFiles(dir string, active map[string]struct{}) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-importStageTTL)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		if _, exists := active[name]; exists {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(name)
		}
	}
}

func validImportCommit(token, version, arch, format, lifecycle string, units, deps []string) bool {
	if len(token) != 32 || version == "" || len(version) > 128 || version == "." || version == ".." ||
		strings.ContainsAny(version, "/\\\x00\r\n") {
		return false
	}
	if _, err := hex.DecodeString(token); err != nil {
		return false
	}
	switch arch {
	case "amd64", "arm64", "armhf", "armv7hf", "all":
	default:
		return false
	}
	if format != "deb" && format != "tar.bz2" {
		return false
	}
	if lifecycle != "" && lifecycle != string(domain.LifecycleAvailable) && lifecycle != string(domain.LifecycleDeprecated) && lifecycle != string(domain.LifecycleRevoked) {
		return false
	}
	for _, unit := range units {
		if unit == "" || len(unit) > 128 || unit[0] == '-' || strings.ContainsAny(unit, "/\\\x00\r\n") || !strings.HasSuffix(unit, ".service") {
			return false
		}
	}
	for _, dep := range deps {
		dep = strings.TrimSpace(dep)
		if dep == "" || len(dep) > 256 || !isAlphaNumeric(dep[0]) || strings.ContainsAny(dep, ";\x00\r\n") {
			return false
		}
	}
	return true
}

func isAlphaNumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
