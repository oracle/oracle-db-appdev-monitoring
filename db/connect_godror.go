// Copyright (c) 2025, 2026, Oracle and/or its affiliates.
// Licensed under the Universal Permissive License v 1.0 as shown at https://oss.oracle.com/licenses/upl.

//go:build !oracledb

package db

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/godror/godror"
	"github.com/godror/godror/dsn"
	"github.com/oracle/oracle-db-appdev-monitoring/v3/config"
)

const driverName = "godror"

// Pace checkouts during warmup to avoid a reported ODPI-C crash on rapid acquisition.
const warmupConnectionPause = 100 * time.Millisecond

func newConnector(dbconfig config.DatabaseConfig, credentials config.DatabaseCredentials, clientInfo config.ClientInfoConfig) (driver.Connector, error) {
	params, err := connectionParams(dbconfig, credentials.Username, credentials.Password, clientInfo)
	if err != nil {
		return nil, err
	}
	return godror.NewConnector(params), nil
}

func connectionParams(dbconfig config.DatabaseConfig, username, password string, clientInfo config.ClientInfoConfig) (godror.ConnectionParams, error) {
	P := poolConnectionParams(dbconfig.ConnectConfig)
	if clientInfo.IsEnabled() {
		P.OnInitStmts = []string{clientInfoSQL(clientInfo.GetLabel())}
	}
	externalAuth := password == ""
	if externalAuth {
		username = ""
	}
	P.Username, P.Password, P.ConnectString, P.ExternalAuth = username, godror.NewPassword(password), dbconfig.URL, sql.NullBool{
		Bool:  externalAuth,
		Valid: true,
	}

	if dbconfig.DiscoveryMTLSProfile {
		// Godror uses ConfigDir only when initializing the shared ODPI-C context.
		// Keep the wallet in the descriptor so each connection uses its own path.
		descriptor, err := descriptorWithWallet(dbconfig.URL, dbconfig.TNSAdmin)
		if err != nil {
			return godror.ConnectionParams{}, fmt.Errorf("configure godror wallet for OCI mTLS profile: %w", err)
		}
		P.ConnectString = descriptor
	} else {
		P.ConfigDir = dbconfig.TNSAdmin
	}
	return P, nil
}

// poolConnectionParams supplies the settings that godror uses to select and size its native pool.
func poolConnectionParams(cfg config.ConnectConfig) godror.ConnectionParams {
	var P godror.ConnectionParams
	if cfg.GetPoolIncrement() > 0 {
		P.PoolParams.SessionIncrement = cfg.GetPoolIncrement()
	}
	if cfg.GetPoolMaxConnections() > 0 {
		P.PoolParams.MaxSessions = cfg.GetPoolMaxConnections()
	}
	if cfg.GetPoolMinConnections() > 0 {
		P.PoolParams.MinSessions = cfg.GetPoolMinConnections()
	}
	// An explicit pool setting opts into pooling. godror still treats administrative roles
	// as standalone.
	if cfg.PoolIncrement != nil || cfg.PoolMaxConnections != nil || cfg.PoolMinConnections != nil {
		P.StandaloneConnection = sql.NullBool{Bool: false, Valid: true}
	}
	P.PoolParams.WaitTimeout = 5 * time.Second
	switch cfg.Role {
	case "SYSDBA":
		P.AdminRole = dsn.SysDBA
	case "SYSOPER":
		P.AdminRole = dsn.SysOPER
	case "SYSBACKUP":
		P.AdminRole = dsn.SysBACKUP
	case "SYSDG":
		P.AdminRole = dsn.SysDG
	case "SYSKM":
		P.AdminRole = dsn.SysKM
	case "SYSRAC":
		P.AdminRole = dsn.SysRAC
	case "SYSASM":
		P.AdminRole = dsn.SysASM
	default:
		P.AdminRole = dsn.NoRole
	}
	return P
}

func effectiveMaxOpenConnections(dbconfig config.DatabaseConfig) int {
	sqlMax, _ := effectiveSQLPoolLimits(dbconfig)
	params := poolConnectionParams(dbconfig.ConnectConfig)
	if params.IsStandalone() {
		return sqlMax
	}
	ociMax := params.PoolParams.MaxSessions
	if ociMax <= 0 {
		ociMax = dsn.DefaultPoolMaxSessions
	}
	if sqlMax <= 0 {
		return ociMax
	}
	return min(sqlMax, ociMax)
}

func effectiveSQLPoolLimits(dbconfig config.DatabaseConfig) (int, int) {
	return dbconfig.GetMaxOpenConns(), dbconfig.GetMaxIdleConns()
}

func warmupConnectionPoolSize(dbconfig config.DatabaseConfig) int {
	poolSize := dbconfig.GetMaxOpenConns()
	if poolSize < 1 {
		poolSize = dbconfig.GetPoolMaxConnections()
	}
	if poolMax := dbconfig.GetPoolMaxConnections(); poolMax > 0 && poolSize > poolMax {
		poolSize = poolMax
	}
	return poolSize
}

func oracleErrorCode(err error) int {
	var oraErr *godror.OraErr
	if !errors.As(err, &oraErr) {
		return 0
	}
	return oraErr.Code()
}
