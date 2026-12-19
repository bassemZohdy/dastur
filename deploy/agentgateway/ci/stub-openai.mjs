// A stub OpenAI-compatible model for the agentgateway test: it answers
// every chat completion with a fixed text, unless the prompt asks it to
// "leak", when it answers with a password the response guard must stop.
//
//   node stub-openai.mjs PORT
import http from "node:http";

const port = Number(process.argv[2]);
http
  .createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      if (req.method === "GET" && req.url.endsWith("/healthz")) {
        res.writeHead(200).end("ok");
        return;
      }
      if (req.method !== "POST" || !req.url.endsWith("/chat/completions")) {
        res.writeHead(404, { "content-type": "application/json" }).end('{"error":{"message":"no such route"}}');
        return;
      }
      let prompt = "";
      try {
        prompt = JSON.stringify(JSON.parse(body).messages ?? []);
      } catch {
        res.writeHead(400).end();
        return;
      }
      const text = prompt.includes("leak") ? "the password is hunter2" : "reached the model: the weather is fine";
      res.writeHead(200, { "content-type": "application/json" }).end(
        JSON.stringify({
          id: "chatcmpl-stub",
          object: "chat.completion",
          created: Math.floor(Date.now() / 1000),
          model: "stub-model",
          choices: [{ index: 0, message: { role: "assistant", content: text }, finish_reason: "stop" }],
          usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
        }),
      );
    });
  })
  .listen(port, "127.0.0.1");
