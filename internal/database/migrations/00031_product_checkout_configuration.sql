-- +goose Up
CREATE TABLE product_checkout_configurations (
  product_id uuid NOT NULL REFERENCES products(id) ON DELETE CASCADE,
  environment text NOT NULL,
  base_url text NOT NULL,
  return_urls jsonb NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (product_id, environment),
  CHECK (environment = btrim(environment) AND environment ~ '^[a-z][a-z0-9-]{0,62}$'),
  CHECK (base_url = btrim(base_url) AND length(base_url) BETWEEN 1 AND 2048),
  CHECK (jsonb_typeof(return_urls) = 'array' AND jsonb_array_length(return_urls) > 0)
);

-- +goose Down
DROP TABLE product_checkout_configurations;
