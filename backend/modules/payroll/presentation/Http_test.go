package presentation

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/mehdihadeli/go-mediatr"

	common "hrportal_backend/common/domain"
	"hrportal_backend/modules/payroll/application/GetSlipGaji"
	"hrportal_backend/modules/payroll/domain"
)

type fakePayrollRepo struct {
	gotNip   string
	gotTahun string
	gotBulan int
}

func (f *fakePayrollRepo) GetSlipGaji(_ context.Context, tahunStr string, bulanNum int, _ string, namaBulanStr string, nip string) (*domain.SlipGaji, error) {
	f.gotNip = nip
	f.gotTahun = tahunStr
	f.gotBulan = bulanNum
	return &domain.SlipGaji{
		IDPublish:    171035,
		NIP:          "196208311986012001",
		NoMesin:      "198601003",
		Nama:         "Surti Kurniasih, Dra.,M.Si.,Dr",
		Prodi:        "KEGURUAN",
		Status:       "DOSEN",
		Mengajar:     450000,
		Pascasarjana: 900000,
		Transpot:     270000,
		GajiKotor:    1620000,
		GajiBersih:   1620000,
		Bulan:        namaBulanStr,
		Tahun:        tahunStr,
	}, nil
}

func TestModulePayroll_DebugRouteBypassesAuthWhileRootRequiresJWT(t *testing.T) {
	mediatr.ClearRequestRegistrations()
	t.Cleanup(mediatr.ClearRequestRegistrations)

	repo := &fakePayrollRepo{}
	if err := mediatr.RegisterRequestHandler[*GetSlipGaji.GetSlipGajiQuery, common.ResultValue[*domain.SlipGaji]](
		GetSlipGaji.NewGetSlipGajiQueryHandler(repo),
	); err != nil {
		t.Fatalf("failed to register handler: %v", err)
	}

	app := fiber.New()
	ModulePayroll(app)

	for _, path := range []string{"/api/v2/payroll/debug?tahun=2026&bulan=10&sid=0031086201", "/api/payroll/debug?tahun=2026&bulan=10&sid=0031086201"} {
		req := httptest.NewRequest("GET", path, nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != 200 {
			t.Fatalf("GET %s status = %d, want 200; body=%s", path, resp.StatusCode, string(body))
		}

		var parsed struct {
			Status string          `json:"status"`
			Data   domain.SlipGaji `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			t.Fatalf("unmarshal response failed: %v; body=%s", err, string(body))
		}
		if parsed.Status != "ok" || parsed.Data.Status != "DOSEN" || parsed.Data.GajiBersih != 1620000 {
			t.Fatalf("unexpected payload for %s: %+v", path, parsed)
		}
		if repo.gotNip != "0031086201" || repo.gotTahun != "2026" || repo.gotBulan != 10 {
			t.Fatalf("unexpected query forwarded: nip=%q tahun=%q bulan=%d", repo.gotNip, repo.gotTahun, repo.gotBulan)
		}
	}

	for _, protectedPath := range []string{"/api/v2/payroll?tahun=2026&bulan=10", "/api/payroll?tahun=2026&bulan=10"} {
		req := httptest.NewRequest("GET", protectedPath, nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", protectedPath, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("GET %s without Authorization status = %d, want 400 from JWTMiddleware", protectedPath, resp.StatusCode)
		}
	}
}
