package rental

import "gorm.io/gorm"

func backfillBillCoverage(db *gorm.DB) error {
	var bills []Bill
	if err := db.Where("coverage_start = '' OR coverage_start IS NULL OR coverage_end = '' OR coverage_end IS NULL").Find(&bills).Error; err != nil {
		return err
	}
	for i := range bills {
		b := &bills[i]
		b.CoverageStart = b.Period
		b.CoverageEnd = b.Period
		if b.Rent != 0 || b.SanitationFee != 0 || b.ManagementFee != 0 || b.ExtraAmount != 0 {
			b.CoverageEnd = addMonths(b.Period, cycleMonths(b.PayCycle)-1)
		}
		if err := db.Model(b).Select("coverage_start", "coverage_end").Updates(*b).Error; err != nil {
			return err
		}
	}
	return nil
}
