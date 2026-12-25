if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(GATEWAY)) throw Error("Requires the loopback fixture")
function received() { return json(http.get(MODEL_URL + "/test/stats").body).calls }
var before = received()
var response = http.post(GATEWAY + "/v1/chat/completions", {
  headers: { "Content-Type": "application/json", "Authorization": "Bearer " + SIM_KEY },
  body: JSON.stringify({model: MODEL, messages: [{role: "user", content: "quota check"}]})
})
if (String(response.status) !== String(EXPECT)) throw Error("Expected " + EXPECT + ", got " + response.status)
var reply = json(response.body)
if (response.status == 200 && reply.usage.total_tokens !== (MODEL === "sim3t-gamma" ? 1110 : 1500)) throw Error("Wrong mock token count")
if (received() - before !== (response.status == 200 ? 1 : 0)) throw Error("Unexpected supplier dispatch count")
console.log("Mock model " + MODEL + " returned HTTP " + response.status)
