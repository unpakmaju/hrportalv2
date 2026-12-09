package infrastructure

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"hrportal_backend/modules/payroll/domain"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNormalizeSlipStatus(t *testing.T) {
	cases := []struct {
		name        string
		slip        domain.SlipGaji
		pegawaiType string
		want        string
	}{
		{
			name: "Surti Kurniasih KOPERT Oktober 2026 normalizes to DOSEN",
			slip: domain.SlipGaji{
				Status:       "KOPERT",
				Jafung:       "Lektor",
				Mengajar:     450000,
				Pascasarjana: 900000,
				Transpot:     270000,
				GajiKotor:    1620000,
				GajiBersih:   1620000,
			},
			pegawaiType: "1",
			want:        "DOSEN",
		},
		{
			name: "KOPERT with zero teaching pay still normalizes to DOSEN",
			slip: domain.SlipGaji{
				Status:   "KOPERT",
				Jafung:   "Lektor",
				Transpot: 270000,
			},
			want: "DOSEN",
		},
		{
			name: "DOSENTT normalizes to DOSEN",
			slip: domain.SlipGaji{Status: "DOSENTT", Mengajar: 240000},
			want: "DOSEN",
		},
		{
			name: "DOSENNUPTK normalizes to DOSEN",
			slip: domain.SlipGaji{Status: "DOSENNUPTK", Mengajar: 300000},
			want: "DOSEN",
		},
		{
			name: "DOSEN stays DOSEN",
			slip: domain.SlipGaji{Status: "DOSEN"},
			want: "DOSEN",
		},
		{
			name: "PEGAWAI without teaching pay stays PEGAWAI",
			slip: domain.SlipGaji{Status: "PEGAWAI", GajiPokok: 2276165},
			want: "PEGAWAI",
		},
		{
			name:        "KONTRAK without teaching pay stays KONTRAK even if pegawais.type_pegawai is dirty",
			slip:        domain.SlipGaji{Status: "KONTRAK", Transpot: 500000},
			pegawaiType: "1",
			want:        "KONTRAK",
		},
		{
			name: "Empty status with teaching pay normalizes to DOSEN",
			slip: domain.SlipGaji{Status: "", Mengajar: 80000},
			want: "DOSEN",
		},
		{
			name:        "Empty status with pegawais.type_pegawai=1 normalizes to DOSEN",
			slip:        domain.SlipGaji{Status: ""},
			pegawaiType: "1",
			want:        "DOSEN",
		},
		{
			name:        "Empty status without jafung/teaching/type_pegawai=1 falls back to PEGAWAI",
			slip:        domain.SlipGaji{Status: ""},
			pegawaiType: "0",
			want:        "PEGAWAI",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeSlipStatus(&tc.slip, tc.pegawaiType)
			if got != tc.want {
				t.Fatalf("normalizeSlipStatus() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsValidPayrollID(t *testing.T) {
	invalid := []string{"", " ", "0", "-", "--", " --- "}
	for _, id := range invalid {
		if isValidPayrollID(id) {
			t.Errorf("isValidPayrollID(%q) = true, want false", id)
		}
	}

	valid := []string{"0031086201", "196208311986012001", "000004043", "10616049757"}
	for _, id := range valid {
		if !isValidPayrollID(id) {
			t.Errorf("isValidPayrollID(%q) = false, want true", id)
		}
	}
}

// --- Lightweight in-memory SQL driver to exercise GORM queries end-to-end without external deps ---

type stubQueryHandler func(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error)

var (
	stubDriverOnce sync.Once
	stubMu         sync.RWMutex
	stubHandlers   = map[string]stubQueryHandler{}
)

type stubDriver struct{}

func (d *stubDriver) Open(dsn string) (driver.Conn, error) {
	stubMu.RLock()
	h := stubHandlers[dsn]
	stubMu.RUnlock()
	if h == nil {
		return nil, fmt.Errorf("no stub handler for dsn %q", dsn)
	}
	return &stubConn{handler: h}, nil
}

type stubConn struct{ handler stubQueryHandler }

func (c *stubConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not implemented") }
func (c *stubConn) Close() error                        { return nil }
func (c *stubConn) Begin() (driver.Tx, error)           { return nil, errors.New("not implemented") }
func (c *stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(strings.ToUpper(query), "SELECT VERSION()") {
		return &stubRows{cols: []string{"VERSION()"}, data: [][]driver.Value{{"8.0.36"}}}, nil
	}
	cols, data, err := c.handler(query, args)
	if err != nil {
		return nil, err
	}
	return &stubRows{cols: cols, data: data}, nil
}

type stubRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func openStubGormDB(t *testing.T, name string, handler stubQueryHandler) *gorm.DB {
	t.Helper()
	stubDriverOnce.Do(func() {
		sql.Register("payroll_stub_mysql", &stubDriver{})
	})
	stubMu.Lock()
	stubHandlers[name] = handler
	stubMu.Unlock()
	t.Cleanup(func() {
		stubMu.Lock()
		delete(stubHandlers, name)
		stubMu.Unlock()
	})

	sqlDB, err := sql.Open("payroll_stub_mysql", name)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	gdb, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm.Open failed: %v", err)
	}
	return gdb
}

var payrollPublishCols = []string{
	"idpublish", "nip", "no_mesin", "nama", "prodi", "status", "jafung",
	"gaji_pokok", "tkeluarga", "tanak", "tpangan", "tstruktural", "tfungsional",
	"mengajar", "nonregular", "D3regular", "D3nonregular", "pascasarjana",
	"transpot", "tkhusus", "bpjs", "astekY", "dplkY", "gajikotor",
	"astekP", "dplkP", "pkoperasi", "pyayasan", "pzakat", "gajibersih",
	"bulan", "tahun",
}

func TestGetSlipGaji_SurtiKurniasih_KopertNormalizedToDosen(t *testing.T) {
	dbSimpeg := openStubGormDB(t, "simpeg_surti", func(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error) {
		switch {
		case strings.Contains(query, "`payroll_publishb`"):
			// args: tahun, bulanNumStr, cleanBulan, namaBulanStr, id, id
			if len(args) >= 6 && args[0].Value == "2026" && args[1].Value == "10" && args[4].Value == "196208311986012001" {
				return payrollPublishCols, [][]driver.Value{{
					int64(171035), "196208311986012001", "198601003", "Surti Kurniasih, Dra.,M.Si.,Dr",
					"KEGURUAN", "KOPERT", "Lektor",
					0.0, 0.0, 0.0, 0.0, 0.0, 0.0,
					450000.0, 0.0, 0.0, 0.0, 900000.0,
					270000.0, 0.0, 0.0, 0.0, 0.0, 1620000.0,
					0.0, 0.0, 0.0, 0.0, 0.0, 1620000.0,
					"10", "2026",
				}}, nil
			}
			return payrollPublishCols, nil, nil
		case strings.Contains(query, "`e_pribadi`"):
			if len(args) >= 2 && args[0].Value == "0031086201" {
				return []string{"nip", "nidn"}, [][]driver.Value{{"196208311986012001", "0031086201"}}, nil
			}
			return []string{"nip", "nidn"}, nil, nil
		default:
			return nil, nil, fmt.Errorf("unexpected simpeg query: %s", query)
		}
	})

	dbSimpegNew := openStubGormDB(t, "newsimpeg_surti", func(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error) {
		if strings.Contains(query, "`pegawais`") && len(args) >= 3 && args[0].Value == "0031086201" {
			return []string{"nip", "nidn_nitk", "nuptk", "type_pegawai"}, [][]driver.Value{
				{"196208311986012001", "0031086201", "2163740641230063", "1"},
			}, nil
		}
		return []string{"nip", "nidn_nitk", "nuptk", "type_pegawai"}, nil, nil
	})

	repo := NewPayrollRepository(nil, dbSimpeg, dbSimpegNew)
	slip, err := repo.GetSlipGaji(context.Background(), "2026", 10, "10", "Oktober", "0031086201")
	if err != nil {
		t.Fatalf("GetSlipGaji returned error: %v", err)
	}

	if slip.Status != "DOSEN" {
		t.Fatalf("Status = %q, want %q", slip.Status, "DOSEN")
	}
	if slip.NoMesin != "198601003" || slip.NIP != "196208311986012001" {
		t.Fatalf("unexpected identity: nip=%q no_mesin=%q", slip.NIP, slip.NoMesin)
	}
	if slip.Mengajar != 450000 || slip.Pascasarjana != 900000 || slip.Transpot != 270000 {
		t.Fatalf("unexpected teaching/transpot: mengajar=%v pasca=%v transpot=%v", slip.Mengajar, slip.Pascasarjana, slip.Transpot)
	}
	if slip.GajiKotor != 1620000 || slip.GajiBersih != 1620000 {
		t.Fatalf("unexpected totals: gajikotor=%v gajibersih=%v", slip.GajiKotor, slip.GajiBersih)
	}
	if slip.Bulan != "Oktober" || slip.Tahun != "2026" {
		t.Fatalf("unexpected period: bulan=%q tahun=%q", slip.Bulan, slip.Tahun)
	}
}

func TestGetSlipGaji_ResolvesViaNewSimpegPegawaisAndBlocksPlaceholderNip(t *testing.T) {
	queriedPlaceholder := false

	dbSimpeg := openStubGormDB(t, "simpeg_fallback", func(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error) {
		switch {
		case strings.Contains(query, "`payroll_publishb`"):
			id, _ := args[4].Value.(string)
			if id == "0" || id == "-" {
				queriedPlaceholder = true
			}
			// Only pegawais.nip resolves 0003056507 -> 196505031988031009 (e_pribadi has stale 196505031988031000)
			if id == "196505031988031009" {
				return payrollPublishCols, [][]driver.Value{{
					int64(171040), "196505031988031009", "198803001", "Dosen Kopertis",
					"MIPA", "KOPERT", "Lektor Kepala",
					0.0, 0.0, 0.0, 0.0, 0.0, 0.0,
					300000.0, 0.0, 0.0, 0.0, 0.0,
					270000.0, 0.0, 0.0, 0.0, 0.0, 570000.0,
					0.0, 0.0, 0.0, 0.0, 0.0, 570000.0,
					"10", "2026",
				}}, nil
			}
			return payrollPublishCols, nil, nil
		case strings.Contains(query, "`e_pribadi`"):
			if args[0].Value == "0003056507" {
				return []string{"nip", "nidn"}, [][]driver.Value{{"196505031988031000", "0003056507"}}, nil
			}
			return []string{"nip", "nidn"}, nil, nil
		default:
			return nil, nil, fmt.Errorf("unexpected simpeg query: %s", query)
		}
	})

	dbSimpegNew := openStubGormDB(t, "newsimpeg_fallback", func(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error) {
		switch args[0].Value {
		case "0003056507":
			return []string{"nip", "nidn_nitk", "nuptk", "type_pegawai"}, [][]driver.Value{
				{"196505031988031009", "0003056507", "", "1"},
			}, nil
		case "8994940022":
			// Dirty placeholder nip="0" in pegawais must NOT be queried against payroll_publishb
			return []string{"nip", "nidn_nitk", "nuptk", "type_pegawai"}, [][]driver.Value{
				{"0", "8994940022", "", "1"},
			}, nil
		}
		return []string{"nip", "nidn_nitk", "nuptk", "type_pegawai"}, nil, nil
	})

	repo := NewPayrollRepository(nil, dbSimpeg, dbSimpegNew)

	// 1. Stale e_pribadi NIP falls through to newsimpeg.pegawais NIP
	slip, err := repo.GetSlipGaji(context.Background(), "2026", 10, "10", "Oktober", "0003056507")
	if err != nil {
		t.Fatalf("expected fallback to pegawais to succeed, got error: %v", err)
	}
	if slip.NIP != "196505031988031009" || slip.Status != "DOSEN" {
		t.Fatalf("unexpected slip: nip=%q status=%q", slip.NIP, slip.Status)
	}

	// 2. Placeholder NIP "0" must never be queried
	_, err = repo.GetSlipGaji(context.Background(), "2026", 10, "10", "Oktober", "8994940022")
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound, got: %v", err)
	}
	if queriedPlaceholder {
		t.Fatal("payroll_publishb was queried with placeholder NIP ('0' or '-')")
	}
}
