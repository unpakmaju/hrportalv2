package infrastructure

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"hrportal_backend/modules/payroll/domain"

	"gorm.io/gorm"
)

type PayrollRepository struct {
	db          *gorm.DB
	dbSimpeg    *gorm.DB
	dbSimpegNew *gorm.DB
}

func NewPayrollRepository(db *gorm.DB, dbSimpeg *gorm.DB, dbSimpegNew *gorm.DB) domain.IPayrollRepository {
	return &PayrollRepository{
		db:          db,
		dbSimpeg:    dbSimpeg,
		dbSimpegNew: dbSimpegNew,
	}
}

func isValidPayrollID(id string) bool {
	s := strings.TrimSpace(id)
	if s == "" || s == "0" || strings.Trim(s, "-") == "" {
		return false
	}
	return true
}

func normalizeSlipStatus(slip *domain.SlipGaji, pegawaiType string) string {
	rawStatus := strings.ToUpper(strings.TrimSpace(slip.Status))
	switch rawStatus {
	case "DOSEN", "DOSENTT", "KOPERT", "DOSENNUPTK":
		return "DOSEN"
	}
	if strings.HasPrefix(rawStatus, "DOSEN") {
		return "DOSEN"
	}
	if slip.Mengajar > 0 || slip.NonRegular > 0 || slip.D3Regular > 0 || slip.D3NonRegular > 0 || slip.Pascasarjana > 0 {
		return "DOSEN"
	}
	if rawStatus == "" {
		if strings.TrimSpace(slip.Jafung) != "" || strings.TrimSpace(pegawaiType) == "1" {
			return "DOSEN"
		}
		return "PEGAWAI"
	}
	return rawStatus
}

func (r *PayrollRepository) GetSlipGaji(ctx context.Context, tahunStr string, bulanNum int, bulanStr string, namaBulanStr string, nip string) (*domain.SlipGaji, error) {
	targetDB := r.db
	if r.dbSimpeg != nil {
		targetDB = r.dbSimpeg
	}
	if targetDB == nil {
		return nil, errors.New("database payroll connection not available")
	}

	cleanTahun := strings.TrimSpace(tahunStr)
	cleanBulan := strings.TrimSpace(bulanStr)
	bulanNumStr := strconv.Itoa(bulanNum)
	cleanID := strings.TrimSpace(nip)
	if !isValidPayrollID(cleanID) {
		return nil, gorm.ErrRecordNotFound
	}

	findSlip := func(id string) (domain.SlipGaji, error) {
		var sg domain.SlipGaji
		err := targetDB.WithContext(ctx).Table("payroll_publishb").Debug().
			Where("tahun = ?", cleanTahun).
			Where("(bulan = ? OR bulan = ? OR bulan = ?)", bulanNumStr, cleanBulan, namaBulanStr).
			Where("(TRIM(nip) = ? OR nip = ?)", id, id).
			First(&sg).Error
		return sg, err
	}

	slipGaji, err := findSlip(cleanID)
	var resolvedTypePegawai string

	// Jika tidak ketemu langsung di payroll_publishb, resolusi NIP dari e_pribadi (unpak_simpeg) lalu pegawais (unpak_newsimpeg)
	if err != nil && errors.Is(err, gorm.ErrRecordNotFound) {
		candidates := make([]string, 0, 4)
		seen := map[string]bool{cleanID: true}
		addCandidate := func(val *string) {
			if val == nil {
				return
			}
			c := strings.TrimSpace(*val)
			if !isValidPayrollID(c) || seen[c] {
				return
			}
			seen[c] = true
			candidates = append(candidates, c)
		}

		var epRows []struct {
			Nip  *string `gorm:"column:nip"`
			Nidn *string `gorm:"column:nidn"`
		}
		_ = targetDB.WithContext(ctx).Table("e_pribadi").Debug().
			Select("nip, nidn").
			Where("(TRIM(nidn) = ? OR TRIM(nip) = ?)", cleanID, cleanID).
			Find(&epRows).Error
		for _, ep := range epRows {
			addCandidate(ep.Nip)
			addCandidate(ep.Nidn)
		}

		if r.dbSimpegNew != nil {
			var pegRows []struct {
				Nip         *string `gorm:"column:nip"`
				NidnNitk    *string `gorm:"column:nidn_nitk"`
				Nuptk       *string `gorm:"column:nuptk"`
				TypePegawai *string `gorm:"column:type_pegawai"`
			}
			_ = r.dbSimpegNew.WithContext(ctx).Table("pegawais").Debug().
				Select("nip, nidn_nitk, nuptk, type_pegawai").
				Where("deleted_at IS NULL").
				Where("(TRIM(nip) = ? OR TRIM(nidn_nitk) = ? OR TRIM(nuptk) = ?)", cleanID, cleanID, cleanID).
				Find(&pegRows).Error
			for _, p := range pegRows {
				addCandidate(p.Nip)
				addCandidate(p.NidnNitk)
				addCandidate(p.Nuptk)
				if resolvedTypePegawai == "" && p.TypePegawai != nil && strings.TrimSpace(*p.TypePegawai) != "" {
					resolvedTypePegawai = strings.TrimSpace(*p.TypePegawai)
				}
			}
		}

		for _, candidate := range candidates {
			slipGaji, err = findSlip(candidate)
			if err == nil {
				break
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
	}

	if err != nil {
		return nil, err
	}

	slipGaji.NIP = strings.TrimSpace(slipGaji.NIP)
	slipGaji.NoMesin = strings.TrimSpace(slipGaji.NoMesin)
	slipGaji.Nama = strings.TrimSpace(slipGaji.Nama)
	slipGaji.Prodi = strings.TrimSpace(slipGaji.Prodi)
	slipGaji.Jafung = strings.TrimSpace(slipGaji.Jafung)

	if strings.TrimSpace(slipGaji.Status) == "" && resolvedTypePegawai == "" && r.dbSimpegNew != nil {
		lookupID := slipGaji.NIP
		if !isValidPayrollID(lookupID) {
			lookupID = cleanID
		}
		var pegType struct {
			TypePegawai *string `gorm:"column:type_pegawai"`
		}
		_ = r.dbSimpegNew.WithContext(ctx).Table("pegawais").Debug().
			Select("type_pegawai").
			Where("deleted_at IS NULL").
			Where("(TRIM(nip) = ? OR TRIM(nidn_nitk) = ? OR TRIM(nuptk) = ?)", lookupID, lookupID, lookupID).
			First(&pegType).Error
		if pegType.TypePegawai != nil {
			resolvedTypePegawai = strings.TrimSpace(*pegType.TypePegawai)
		}
	}

	slipGaji.Status = normalizeSlipStatus(&slipGaji, resolvedTypePegawai)

	if namaBulanStr != "" {
		slipGaji.Bulan = namaBulanStr
	}

	return &slipGaji, nil
}
