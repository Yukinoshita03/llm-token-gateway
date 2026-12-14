-- KEYS[1] 余额键，ARGV[1] 初始余额，ARGV[2] 预冻结金额（单位均为 micro）。
-- Go 传入规范的十进制 int64 字符串。只在首次访问时写入余额。
local key = KEYS[1]
local amount = ARGV[2]
redis.call("SET", key, ARGV[1], "NX")
local balance = redis.call("GET", key)

-- 允许结算补扣产生负余额；负余额视为额度不足，直接拒绝本次预冻结。
if string.match(balance, "^%-[1-9][0-9]*$") then
    return 0
end

-- 拒绝损坏的余额，避免把异常当成额度不足。
if balance ~= "0" and not string.match(balance, "^[1-9][0-9]*$") then
    return redis.error_reply("invalid quota balance")
end

-- Lua 的 tonumber 无法精确表示全部 int64。先比较位数，等长时按字典序比较。
if #balance < #amount or (#balance == #amount and balance < amount) then
    return 0
end

redis.call("DECRBY", key, amount)
return 1
