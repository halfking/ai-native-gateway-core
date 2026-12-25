if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(GATEWAY)) throw Error("Requires the loopback fixture")
function received() { return json(http.get(TOOLS_URL).body).calls["/catalog/mcp"] || 0 }
var before = received()
var response = http.post(GATEWAY + "/mcp", {
  headers: { "Content-Type": "application/json", "Authorization": "Bearer " + SIM_KEY },
  body: JSON.stringify({jsonrpc: "2.0", id: 31, method: "tools/call", params: {name: "catalog__lookup", arguments: {}}})
})
var reply = json(response.body)
if (ALLOWED === 'yes' && !(response.status == 200 && reply.result.content[0].text === 'mock-ok')) throw Error('Tool invocation failed ' + response.status)
if (ALLOWED === 'no' && (!reply.error || response.status < 400)) throw Error('Blocked tool reached the upstream ' + response.status)
if (received() - before !== (ALLOWED === "yes" ? 1 : 0)) throw Error("Unexpected MCP dispatch count")
console.log("Tool approval=" + ALLOWED + " HTTP " + response.status)
