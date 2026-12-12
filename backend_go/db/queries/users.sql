-- name: CreateUser :one
INSERT INTO users (email, name, avatar_url)
VALUES ($1, $2, $3)
RETURNING *;

-- name: LockUser :exec
-- Locks the user's row until the transaction ends, serialising per-user
-- check-then-act operations (monitor limit, last-provider guard). Run it as a
-- separate statement BEFORE the check: in READ COMMITTED each statement takes
-- a fresh snapshot, so the check then sees whatever the previous lock holder
-- committed. A lock taken inside the checking statement itself does not
-- refresh that statement's snapshot, which let concurrent requests both pass.
SELECT id FROM users
WHERE id = $1
FOR UPDATE;

-- name: GetUserByID :one
SELECT * FROM users
WHERE id = $1;

-- name: UpdateUserProfile :one
UPDATE users
SET name = $2, email = $3
WHERE id = $1
RETURNING *;

-- name: DeleteUser :exec
DELETE FROM users
WHERE id = $1;
