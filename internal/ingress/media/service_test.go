// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

const (
	testOrgID     = "org_media_01"
	testProjectID = "prj_media_01"
	testEnvID     = "env_01"
	testBaseMs    = int64(1_700_000_000_000)
)

type fakePricer struct{}

func picoMul(units, perUnit uint64) fixedpoint.Uint128Pico {
	p, err := fixedpoint.FromUint64(units).MulU64(perUnit)
	if err != nil {
		panic(err)
	}
	return p
}

func (fakePricer) EstimateImage(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := fakePricer{}.ImageCost(context.Background(), media.Scope{}, "v", count, pixels)
	return "rcv_fake0000001", "conn_fake01", cost, nil
}
func (fakePricer) ImageCost(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (fixedpoint.Uint128Pico, error) {
	a := picoMul(count, 40_000_000)
	b := picoMul(pixels, 4)
	return a.Add(b)
}
func (fakePricer) EstimateVideo(_ context.Context, _ media.Scope, _ string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := fakePricer{}.VideoCost(context.Background(), media.Scope{}, "m", "c", durationMs)
	return "rcv_fake0000001", "conn_fake01", cost, nil
}
func (fakePricer) VideoCost(_ context.Context, _ media.Scope, _, _ string, renderedMs int64) (fixedpoint.Uint128Pico, error) {
	return picoMul(uint64(max64(renderedMs, 0)), 100), nil
}
func (fakePricer) EstimateTTS(_ context.Context, _ media.Scope, _ string, chars uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := fakePricer{}.TTSCost(context.Background(), media.Scope{}, "v", chars)
	return "rcv_fake0000001", "conn_fake01", cost, nil
}
func (fakePricer) TTSCost(_ context.Context, _ media.Scope, _ string, chars uint64) (fixedpoint.Uint128Pico, error) {
	return picoMul(chars, 15), nil
}
func (fakePricer) EstimateAudio(_ context.Context, _ media.Scope, _ string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := fakePricer{}.AudioCost(context.Background(), media.Scope{}, "v", durationMs)
	return "rcv_fake0000001", "conn_fake01", cost, nil
}
func (fakePricer) AudioCost(_ context.Context, _ media.Scope, _ string, durationMs int64) (fixedpoint.Uint128Pico, error) {
	return picoMul(uint64(max64(durationMs, 0)), 100), nil
}
func (fakePricer) EstimateOCR(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := fakePricer{}.OCRCost(context.Background(), media.Scope{}, "v", pages, annotated)
	return "rcv_fake0000001", "conn_fake01", cost, nil
}
func (fakePricer) OCRCost(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (fixedpoint.Uint128Pico, error) {
	a := picoMul(pages, 1_500_000)
	b := picoMul(annotated, 500_000)
	return a.Add(b)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

type fakeUpstream struct {
	images        media.ImageUpstreamResult
	imageErr      error
	speechAudio   []byte
	speechErr     error
	transcribe    media.TranscribeUpstreamResult
	transcribeErr error
	ocrResult     media.OCRUpstreamResult
	ocrErr        error
	submitErr     error

	generatedCalls  int
	editedCalls     int
	speechCalls     int
	transcribeCalls int
	ocrCalls        int
	submitted       []*media.JobRecord
	editImageSize   int64
	editMaskSize    int64
	sttAudioSize    int64
	ocrDocSize      int64
	lastPrompt      string
}

func (f *fakeUpstream) GenerateImage(_ context.Context, _ media.Scope, _, _, prompt, _, _ string, _, _, _ int64) (media.ImageUpstreamResult, error) {
	f.generatedCalls++
	f.lastPrompt = prompt
	if f.imageErr != nil {
		return media.ImageUpstreamResult{}, f.imageErr
	}
	return f.images, nil
}

func (f *fakeUpstream) EditImage(_ context.Context, _ media.Scope, _, _, prompt, _, _ string, _, _, _ int64, image, mask io.ReaderAt, imageSize, maskSize int64) (media.ImageUpstreamResult, error) {
	f.editedCalls++
	f.lastPrompt = prompt
	f.editImageSize = imageSize
	f.editMaskSize = maskSize
	if image != nil {
		_, _ = io.Copy(io.Discard, io.NewSectionReader(image, 0, imageSize))
	}
	if mask != nil {
		_, _ = io.Copy(io.Discard, io.NewSectionReader(mask, 0, maskSize))
	}
	if f.imageErr != nil {
		return media.ImageUpstreamResult{}, f.imageErr
	}
	return f.images, nil
}

func (f *fakeUpstream) SynthesizeSpeech(_ context.Context, _ media.Scope, _, _, _, _, _ string) (media.SpeechUpstreamResult, error) {
	f.speechCalls++
	if f.speechErr != nil {
		return media.SpeechUpstreamResult{}, f.speechErr
	}
	return media.SpeechUpstreamResult{Audio: f.speechAudio, ContentType: "audio/opus"}, nil
}

func (f *fakeUpstream) TranscribeAudio(_ context.Context, _ media.Scope, _, _, _ string, _ bool, audio io.ReaderAt, audioSize int64) (media.TranscribeUpstreamResult, error) {
	f.transcribeCalls++
	f.sttAudioSize = audioSize
	if audio != nil {
		_, _ = io.Copy(io.Discard, io.NewSectionReader(audio, 0, audioSize))
	}
	if f.transcribeErr != nil {
		return media.TranscribeUpstreamResult{}, f.transcribeErr
	}
	return f.transcribe, nil
}

func (f *fakeUpstream) ExtractOCR(_ context.Context, _ media.Scope, _, _ string, _ bool, _ json.RawMessage, document io.ReaderAt, documentSize int64) (media.OCRUpstreamResult, error) {
	f.ocrCalls++
	f.ocrDocSize = documentSize
	if document != nil {
		_, _ = io.Copy(io.Discard, io.NewSectionReader(document, 0, documentSize))
	}
	if f.ocrErr != nil {
		return media.OCRUpstreamResult{}, f.ocrErr
	}
	return f.ocrResult, nil
}

func (f *fakeUpstream) SubmitVideo(_ context.Context, _ media.Scope, job *media.JobRecord) error {
	f.submitted = append(f.submitted, job)
	return f.submitErr
}

type fakeTrust struct{ policy media.TrustPolicy }

func (f fakeTrust) TrustPolicy(_ context.Context, _ media.Scope, _, _ string) (media.TrustPolicy, error) {
	return f.policy, nil
}

type mediaEnv struct {
	db       *sql.DB
	svc      *media.Service
	upstream *fakeUpstream
	nowMs    int64
	store    *staging.Store
	ledger   *ledger.Service
}

func fullScope() media.Scope {
	grants := map[string]bool{}
	for _, g := range media.AllGrants {
		grants[g] = true
	}
	return media.Scope{OrgID: testOrgID, ProjectID: testProjectID, EnvID: testEnvID, VirtualKeyID: "vk_media_01", ModalityGrants: grants}
}

func scopeWithGrants(grants ...string) media.Scope {
	m := map[string]bool{}
	for _, g := range grants {
		m[g] = true
	}
	s := fullScope()
	s.ModalityGrants = m
	return s
}

type fakeWrapper struct {
	db  *sql.DB
	key []byte
}

func (w *fakeWrapper) ensurePEK(ctx context.Context, orgID, projectID string, now int64) error {
	if _, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES (?, 'kek-test', X'00', X'00', ?, ?)`, orgID, now, now); err != nil {
		return err
	}
	_, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES (?, ?, X'00', X'00', ?, ?)`, orgID, projectID, now, now)
	return err
}

func (w *fakeWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	if err := w.ensurePEK(ctx, orgID, projectID, 1_700_000_000_000); err != nil {
		return nil, 0, err
	}
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, 0, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, 0, err
	}
	return gcm.Seal(nil, nil, fileDEK, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID)), 1, nil
}

func (w *fakeWrapper) UnwrapFileDEK(_ context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, wrapped, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID))
}

func newMediaEnv(t *testing.T) *mediaEnv {
	t.Helper()
	ctx := context.Background()
	env := &mediaEnv{nowMs: testBaseMs}
	nowFn := func() int64 { return env.nowMs }
	dbPath := filepath.Join(t.TempDir(), "media.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	env.db = st.RawDB()
	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: testOrgID, Slug: "media-org", DisplayName: "Media Org",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Tenancy().CreateProject(ctx, testOrgID, port.CreateProjectParams{
		ID: testProjectID, Slug: "media-proj", DisplayName: "Media Proj",
	}); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir:       filepath.Join(t.TempDir(), "staged"),
		Wrapper:       &fakeWrapper{db: st.RawDB(), key: key},
		NowMs:         nowFn,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	env.store = store
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatal(err)
	}
	env.ledger = ledgerSvc
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: testOrgID, ScopeType: ledger.ScopeProject, ScopeID: testProjectID,
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: env.nowMs - 10_000,
		PeriodEndMs: env.nowMs + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatal(err)
	}
	env.upstream = &fakeUpstream{
		images: media.ImageUpstreamResult{Images: []media.UpstreamImage{
			{URL: "https://cdn.example/img1.png", Width: 1024, Height: 1024},
			{URL: "https://cdn.example/img2.png", Width: 1024, Height: 1024},
		}},
		speechAudio: []byte("fake-opus-audio-bytes"),
		transcribe:  media.TranscribeUpstreamResult{Text: "hello world", Language: "en", DurationMs: 900_000},
	}
	svc, err := media.NewService(media.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Ledger: ledgerSvc, Staging: store,
		Pricer:   fakePricer{},
		Scanner:  files.GuardrailTextScanner{},
		Redactor: media.SpanRedactor{},
		Trust:    fakeTrust{policy: media.TrustPolicy{EndpointTrusted: true}},
		Upstream: env.upstream,
		NowMs:    func() int64 { return env.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	env.svc = svc
	return env
}

func (e *mediaEnv) setTrust(p media.TrustPolicy) {
	e.svc.Trust = fakeTrust{policy: p}
}

func (e *mediaEnv) escrowCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM budget_escrows WHERE org_id = ?`, testOrgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *mediaEnv) getEscrow(t *testing.T, escrowID string) *ledger.BudgetEscrow {
	t.Helper()
	esc, err := e.ledger.GetBudgetEscrow(context.Background(), testOrgID, escrowID)
	if err != nil {
		t.Fatal(err)
	}
	return esc
}

func picoInt64Of(t *testing.T, p fixedpoint.Uint128Pico) int64 {
	t.Helper()
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed || rem != 0 {
		t.Fatalf("pico %s not micros-exact (micros=%d rem=%d overflow=%v)", p, micros, rem, overflowed)
	}
	return micros
}

func stageReady(t *testing.T, e *mediaEnv, scope media.Scope, purpose staging.Purpose, filename, mime string, data []byte) *staging.FileRecord {
	t.Helper()
	ctx := context.Background()
	sess, _, err := e.store.BeginUpload(ctx, staging.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, staging.UploadMeta{
		Filename: filename, Purpose: purpose, CreatedByVKeyID: scope.VirtualKeyID,
		DeclaredSize: int64(len(data)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if err := e.store.MarkReady(ctx, staging.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, sess.FileID(), mime, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	rec, err := e.store.Get(ctx, staging.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, sess.FileID())
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func pngBytes(w, h int, total int) []byte {
	head := make([]byte, 24)
	copy(head, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(head[8:12], 13)
	copy(head[12:16], "IHDR")
	binary.BigEndian.PutUint32(head[16:20], uint32(w))
	binary.BigEndian.PutUint32(head[20:24], uint32(h))
	out := make([]byte, total)
	copy(out, head)
	return out
}

func wavBytes(sampleRate, channels, bits, millis int) []byte {
	byteRate := sampleRate * channels * bits / 8
	dataBytes := byteRate * millis / 1000
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataBytes))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(byteRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels*bits/8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bits))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataBytes))
	buf.Write(make([]byte, dataBytes))
	return buf.Bytes()
}

func pdfBytes(pages int) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	b.WriteString("2 0 obj << /Type /Pages /Kids [")
	for i := 0; i < pages; i++ {
		b.WriteString("3 0 R ")
	}
	b.WriteString("] /Count " + fmt.Sprint(pages) + " >> endobj\n")
	for i := 0; i < pages; i++ {
		b.WriteString("3 0 obj << /Type /Page /Contents <</Length 4>> >> endobj\n")
	}
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF\n")
	return []byte(b.String())
}
