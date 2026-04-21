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

-- Sync counters from the shared dict (incremented by ratelimit.lua) into
-- Prometheus counters. Called on each /metrics scrape.
function _M.sync_and_collect()
    local dict = ngx.shared.ratelimit_metrics

    local checks = dict:get("checks_total") or 0
    local exceeded = dict:get("exceeded_total") or 0
    local forwarded = dict:get("forwarded_total") or 0

    -- Prometheus library tracks cumulative values internally, so we reset
    -- the counter to the current dict value by using .set on the underlying metric.
    -- Since lua-resty-prometheus counters only support :inc(), we track the
    -- last-synced values and increment by the delta.
    local last_checks = dict:get("last_checks") or 0
    local last_exceeded = dict:get("last_exceeded") or 0
    local last_forwarded = dict:get("last_forwarded") or 0

    local delta_checks = checks - last_checks
    local delta_exceeded = exceeded - last_exceeded
    local delta_forwarded = forwarded - last_forwarded

    if delta_checks > 0 then
        metric_checks:inc(delta_checks)
        dict:set("last_checks", checks)
    end
    if delta_exceeded > 0 then
        metric_exceeded:inc(delta_exceeded)
        dict:set("last_exceeded", exceeded)
    end
    if delta_forwarded > 0 then
        metric_forwarded:inc(delta_forwarded)
        dict:set("last_forwarded", forwarded)
    end

    _M.prom:collect()
end

return _M
