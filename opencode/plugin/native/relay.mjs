import net from "node:net";

const endpoint = process.env.AGY_NATIVE_SOCKET;
const capability = process.env.AGY_NATIVE_CAPABILITY;
if (!endpoint || !capability) process.exit(2);

const socket = net.connect(endpoint);
// Authenticate before forwarding any of agy's JSON-RPC messages.
socket.write(capability + "\n");
for (const stream of [process.stdin, process.stdout, socket]) stream.on("error", () => process.exit(1));
socket.on("close", () => process.exit(0));
process.stdin.pipe(socket).pipe(process.stdout);
