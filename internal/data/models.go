package data

import (
	"database/sql"
	"errors"
)

var (
	ErrRecordNotFound = errors.New("record not found")
	ErrEditConflict   = errors.New("edit conflict")
)

type Models struct {
	Users          UsersModel
	Tokens         TokenModel
	Permissions    PermissionModel
	Edocs          EdocModel
	Projects       ProjectsModel
	TariffSchemes  TariffSchemesModel
	Devices        DevicesModel
	Telemetry      TelemetryModel
	SolarEstimates SolarEstimatesModel
	Admin          AdminModel
}

func NewModels(db *sql.DB) Models {
	return Models{
		Users:          UsersModel{DB: db},
		Tokens:         TokenModel{DB: db},
		Permissions:    PermissionModel{DB: db},
		Edocs:          EdocModel{DB: db},
		Projects:       ProjectsModel{DB: db},
		TariffSchemes:  TariffSchemesModel{DB: db},
		Devices:        DevicesModel{DB: db},
		Telemetry:      TelemetryModel{DB: db},
		SolarEstimates: SolarEstimatesModel{DB: db},
		Admin:          AdminModel{DB: db},
	}
}
