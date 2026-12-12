-- KEYS[1] 是当前分钟的 RPM 键，KEYS[2] 是同一窗口的 TPM 键。
-- TODO: 读取两个计数器，键不存在时按 0 处理。
local usedRPM = tonumber(redis.call("GET",KEYS[1]) or "0")
local usedTPM = tonumber(redis.call("GET",KEYS[2]) or "0")

local rpmLimit = tonumber(ARGV[1])
local tpmLimit = tonumber(ARGV[2])
local estimatedTokens = tonumber(ARGV[3])

if usedRPM + 1 > rpmLimit then
    return -1
end
if usedTPM + estimatedTokens > tpmLimit then
    return -2
end

redis.call("INCR",KEYS[1])

redis.call("INCRBY",KEYS[2],estimatedTokens)

redis.call("EXPIRE",KEYS[1],120,"NX")
redis.call("EXPIRE",KEYS[2],120,"NX")
return 1