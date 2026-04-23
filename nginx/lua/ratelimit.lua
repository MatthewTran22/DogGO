local redis = require "resty.redis"
local str = require "resty.string"
local resty_sha256 = require "resty.sha256"

local _M = {}

-- Lua script for atomic INCR + EXPIRE in Redis.
-- Same logic as the Go implementation: increment the key and set TTL on first increment.
local INCR_WITH_EXPIRE = [[
local count = redis.call("INCR", KEYS[1])
if count == 1 then
    redis.call("EXPIRE", KEYS[1], ARGV[1])
end
return count
]]

-- Parse REDIS_URL into host, port, db components.
-- Supports redis://host:port/db format.
-- Returns host, port, db on success; nil, err_msg on failure.
local function parse_redis_url(url)
    if not url or url == "" then
        return nil, "REDIS_URL is missing or empty"
    end
    local host = url:match("redis://([^:/]+)")
    if not host then
        return nil, "REDIS_URL is malformed (expected redis://host[:port][/db])"
    end
    local port = tonumber(url:match(":(%d+)", 9)) or 6379   -- skip "redis://" (8 chars)
    local db   = tonumber(url:match("/(%d+)$"))      or 0
    return host, port, db
end

-- Module-level config, set once at init time.
local redis_host, redis_port, redis_db
local rate_limit
local rate_limit_window = 60

function _M.init()
    local host, port_or_err, db = parse_redis_url(os.getenv("REDIS_URL"))
    if not host then
        error("ratelimit: " .. port_or_err)
    end
    redis_host, redis_port, redis_db = host, port_or_err, db

    rate_limit = tonumber(os.getenv("RATE_LIMIT"))
    if not rate_limit or rate_limit <= 0 then
        error("ratelimit: RATE_LIMIT env var is missing or invalid")
    end

    ngx.log(ngx.NOTICE, "ratelimit: redis=", redis_host, ":", redis_port, "/", redis_db,
            " limit=", rate_limit, "/min")
end

-- Extract bearer token from Authorization header.
-- Returns token string or nil.
local function parse_bearer(header)
    if not header then
        return nil
    end
    local token = header:match("^Bearer%s+(.+)$")
    if not token or token:match("^%s*$") then
        return nil
    end
    return token
end

-- SHA-256 hash a string, return hex-encoded result.
local function sha256_hex(input)
    local sha = resty_sha256:new()
    sha:update(input)
    local digest = sha:final()
    return str.to_hex(digest)
end

-- Check rate limit for the current request.
-- Sets response status and body if rate limited or unauthorized.
-- Returns true if request should be forwarded, false if handled.
function _M.check()
    local auth_header = ngx.req.get_headers()["Authorization"]
    local token = parse_bearer(auth_header)
    if not token then
        ngx.status = 401
        ngx.say("missing or invalid Authorization header")
        return ngx.exit(401)
    end

    local key_hash = sha256_hex(token)
    local redis_key = "rl:" .. key_hash

    -- Increment metrics: checks total
    local checks_metric = ngx.shared.ratelimit_metrics
    checks_metric:incr("checks_total", 1, 0)

    -- Connect to Redis
    local red = redis:new()
    red:set_timeout(1000) -- 1 second

    local ok, err = red:connect(redis_host, redis_port)
    if not ok then
        ngx.log(ngx.ERR, "ratelimit: redis connect error: ", err)
        -- Fail open: forward the request
        checks_metric:incr("forwarded_total", 1, 0)
        return
    end

    if redis_db > 0 then
        local ok_select, err_select = red:select(redis_db)
        if not ok_select then
            ngx.log(ngx.ERR, "ratelimit: redis select error: ", err_select)
            red:set_keepalive(10000, 100)
            checks_metric:incr("forwarded_total", 1, 0)
            return
        end
    end

    -- Atomic increment + expire
    local count, redis_err = red:eval(INCR_WITH_EXPIRE, 1, redis_key, rate_limit_window)
    if not count then
        ngx.log(ngx.ERR, "ratelimit: redis eval error: ", redis_err)
        -- Fail open: forward the request
        red:set_keepalive(10000, 100)
        checks_metric:incr("forwarded_total", 1, 0)
        return
    end

    -- Return connection to pool
    red:set_keepalive(10000, 100)

    if tonumber(count) > rate_limit then
        checks_metric:incr("exceeded_total", 1, 0)
        ngx.status = 429
        ngx.say("rate limit exceeded")
        return ngx.exit(429)
    end

    checks_metric:incr("forwarded_total", 1, 0)
    -- Request proceeds to proxy_pass
end

return _M
