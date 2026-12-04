package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tociva/billmesh/internal/checkout"
)

type productCheckoutConfigurationInput struct {
	Environment     string   `json:"environment"`
	ReturnURLs      []string `json:"return_urls"`
	ExpectedVersion int64    `json:"expected_version"`
}

type productCheckoutConfigurationRecord struct {
	ProductID   uuid.UUID `json:"product_id"`
	Environment string    `json:"environment"`
	ReturnURLs  []string  `json:"return_urls"`
	Version     int64     `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func normalizeCheckoutConfiguration(input productCheckoutConfigurationInput) productCheckoutConfigurationInput {
	input.Environment = strings.TrimSpace(input.Environment)
	if input.ReturnURLs == nil {
		input.ReturnURLs = []string{}
	}
	for index := range input.ReturnURLs {
		input.ReturnURLs[index] = strings.TrimSpace(input.ReturnURLs[index])
	}
	return input
}

func validateCheckoutConfiguration(product, fallback string, input productCheckoutConfigurationInput) error {
	if !delegationEnvironmentPattern.MatchString(input.Environment) {
		return errors.New("environment must be a lowercase, hyphenated identifier")
	}
	if input.ExpectedVersion < 0 {
		return errors.New("expected_version cannot be negative")
	}
	if len(input.ReturnURLs) == 0 {
		return errors.New("return_urls must contain at least one URL")
	}
	seen := make(map[string]struct{}, len(input.ReturnURLs))
	registrations := make([]checkout.ReturnURLRegistration, 0, len(input.ReturnURLs))
	for _, value := range input.ReturnURLs {
		if value == "" {
			return errors.New("return_urls cannot contain an empty URL")
		}
		if _, exists := seen[value]; exists {
			return errors.New("return_urls must be unique")
		}
		seen[value] = struct{}{}
		registrations = append(registrations, checkout.ReturnURLRegistration{Template: value})
	}
	_, err := checkout.NewReturnURLPolicy(product, input.Environment, registrations, fallback)
	return err
}

func scanProductCheckoutConfiguration(row pgx.Row) (productCheckoutConfigurationRecord, error) {
	var record productCheckoutConfigurationRecord
	var raw []byte
	err := row.Scan(&record.ProductID, &record.Environment, &raw, &record.Version, &record.CreatedAt, &record.UpdatedAt)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(raw, &record.ReturnURLs); err != nil {
		return record, err
	}
	return record, nil
}

func (a *API) listProductCheckoutConfigurations(w http.ResponseWriter, r *http.Request) {
	productID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid product id")
		return
	}
	rows, err := a.pool.Query(r.Context(), `SELECT product_id,environment,return_urls,version,created_at,updated_at
		FROM product_checkout_configurations WHERE product_id=$1 ORDER BY environment`, productID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	defer rows.Close()
	items := []productCheckoutConfigurationRecord{}
	for rows.Next() {
		item, err := scanProductCheckoutConfiguration(rows)
		if err != nil {
			writeDBError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *API) putProductCheckoutConfiguration(w http.ResponseWriter, r *http.Request) {
	productID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid product id")
		return
	}
	var input productCheckoutConfigurationInput
	if !decode(w, r, &input) {
		return
	}
	pathEnvironment := strings.TrimSpace(r.PathValue("environment"))
	if bodyEnvironment := strings.TrimSpace(input.Environment); bodyEnvironment != "" && bodyEnvironment != pathEnvironment {
		writeError(w, http.StatusBadRequest, "body environment must match the request path")
		return
	}
	input.Environment = pathEnvironment
	input = normalizeCheckoutConfiguration(input)

	var saved productCheckoutConfigurationRecord
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		var product string
		if err := tx.QueryRow(r.Context(), `SELECT slug FROM products WHERE id=$1 FOR UPDATE`, productID).Scan(&product); err != nil {
			return err
		}
		if err := validateCheckoutConfiguration(product, a.hostedCheckout.fallbackURL, input); err != nil {
			return catalogueValidationError{err.Error()}
		}
		raw, err := json.Marshal(input.ReturnURLs)
		if err != nil {
			return err
		}
		var before map[string]any
		if input.ExpectedVersion == 0 {
			saved, err = scanProductCheckoutConfiguration(tx.QueryRow(r.Context(), `INSERT INTO product_checkout_configurations(product_id,environment,return_urls)
				VALUES($1,$2,$3::jsonb) RETURNING product_id,environment,return_urls,version,created_at,updated_at`, productID, input.Environment, raw))
		} else {
			var previous productCheckoutConfigurationRecord
			previous, err = scanProductCheckoutConfiguration(tx.QueryRow(r.Context(), `SELECT product_id,environment,return_urls,version,created_at,updated_at
				FROM product_checkout_configurations WHERE product_id=$1 AND environment=$2 FOR UPDATE`, productID, input.Environment))
			if err == nil {
				if previous.Version != input.ExpectedVersion {
					return errCatalogueVersionConflict
				}
				before = map[string]any{"environment": previous.Environment, "return_urls": previous.ReturnURLs, "version": previous.Version}
				saved, err = scanProductCheckoutConfiguration(tx.QueryRow(r.Context(), `UPDATE product_checkout_configurations
					SET return_urls=$3::jsonb,version=version+1,updated_at=now() WHERE product_id=$1 AND environment=$2
					RETURNING product_id,environment,return_urls,version,created_at,updated_at`, productID, input.Environment, raw))
			}
		}
		if err != nil {
			return err
		}
		after := map[string]any{"environment": saved.Environment, "return_urls": saved.ReturnURLs, "version": saved.Version}
		return a.writeCatalogueAudit(r.Context(), tx, "checkout_configuration.update", "product_checkout_configuration", productID, before, after)
	})
	if err != nil {
		var pgErr *pgconn.PgError
		var validationErr catalogueValidationError
		switch {
		case errors.As(err, &pgErr) && pgErr.Code == "23505":
			writeError(w, http.StatusConflict, "checkout configuration already exists")
		case errors.Is(err, errCatalogueVersionConflict):
			writeError(w, http.StatusConflict, "checkout configuration changed; reload and retry")
		case errors.As(err, &validationErr):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, pgx.ErrNoRows):
			writeError(w, http.StatusNotFound, "product or checkout configuration not found")
		default:
			writeDBError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, saved)
}
