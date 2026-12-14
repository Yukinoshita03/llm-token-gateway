-- KEYS[1] 余额键，ARGV[1] 结算调整额 delta = frozenMicro - actualMicro（正数退款，负数补扣，允许扣成负数）。
local key = KEYS[1]
local balance = redis.call("GET", key)

if not balance then
    return redis.error_reply("quota balance not initialized")
end
if balance ~= "0" and not string.match(balance, "^%-?[1-9][0-9]*$") then
    return redis.error_reply("invalid quota balance")
end

return redis.call("INCRBY", key, ARGV[1])
