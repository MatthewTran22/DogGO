local prometheus = require "prometheus"

local _M = {}

local metric_checks
local metric_exceeded
local metric_forwarded

function _M.init()
    local prom = prometheus.init("prometheus_metrics")
    metric_checks = prom:counter("watchemgo_ratelimit_checks_total",
                                 "Total rate limit checks performed.")
    metric_exceeded = prom:counter("watchemgo_ratelimit_exceeded_total",
                                   "Total requests rejected by rate limiter (429).")
    metric_forwarded = prom:counter("watchemgo_ratelimit_forwarded_total",
                                    "Total requests forwarded to upstream after passing rate limit.")
    _M.prom = prom
end

-- lua-resty-prometheus counters only support :inc(), so we track the
-- last-synced value per counter and increment by the delta on each scrape.
local function sync_counter(dict, metric, name)
    local current = dict:get(name .. "_total") or 0
    local last = dict:get("last_" .. name) or 0
    local delta = current - last
    if delta > 0 then
        metric:inc(delta)
        dict:set("last_" .. name, current)
    end
end

-- Sync counters from the shared dict (incremented by ratelimit.lua) into
-- Prometheus counters. Called on each /metrics scrape.
function _M.sync_and_collect()
    local dict = ngx.shared.ratelimit_metrics
    sync_counter(dict, metric_checks, "checks")
    sync_counter(dict, metric_exceeded, "exceeded")
    sync_counter(dict, metric_forwarded, "forwarded")
    _M.prom:collect()
end

return _M
