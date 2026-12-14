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