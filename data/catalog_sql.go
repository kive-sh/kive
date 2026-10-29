// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

// Catalog SELECT projections formerly exposed as cat_* SQLite views.
// Callers may query these directly or wrap them as subqueries.

const CatalogKVSQL = `
SELECT * FROM (
	SELECT namespace, key,
		(CASE
			WHEN value LIKE 'enc:v1:%' THEN '[encrypted]'
			WHEN LENGTH(value) > 50 THEN substr(value, 1, 50) || '...'
			ELSE value
		END) as value,
		max(version) as version, ttl, created_date, deleted
	FROM key_value GROUP BY namespace, key
) t ORDER BY namespace, key`

// CatalogDeploymentsSQL projects allocation plan hashes from public_id left-joined
// to allocation_hashes. removed/disabled/version are filled in Go by ListCatalogDeployments.
const CatalogDeploymentsSQL = `
SELECT p.public_id AS alloc_id,
       p.natural_key AS natural_key,
       ifnull(h.pending_hash, '') AS pending_hash,
       ifnull(h.applied_hash, '') AS applied_hash,
       ifnull(h.applied_version, '') AS applied_version
FROM public_id p
LEFT JOIN allocation_hashes h ON h.alloc_id = p.public_id
WHERE p.kind = 'allocation'`
