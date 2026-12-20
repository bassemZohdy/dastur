// A stub OpenAI-compatible model for the agentgateway test: it answers
// every chat completion with a fixed text, unless the prompt asks it to
// "leak", when it answers with a password the response guard must stop.
// Asked for a stream ("stream": true) it streams the same text, as a real
// model does, so the test notices a gateway that lets a stream through.
//
//   node stub-openai.mjs PORT
import http from "node:http";

const port = Number(process.argv[2]);
const base = { id: "chatcmpl-stub", created: Math.floor(Date.now() / 1000), model: "stub-model" };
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
      let request;
      try {
        request = JSON.parse(body);
      } catch {
        res.writeHead(400).end();
        return;
      }
      const prompt = JSON.stringify(request.messages ?? []);
      const text = prompt.includes("leak") ? "the password is hunter2" : "reached the model: the weather is fine";
      if (request.stream) {
        res.writeHead(200, { "content-type": "text/event-stream" });
        const chunk = (delta, finish) =>
          res.write(`data: ${JSON.stringify({ ...base, object: "chat.completion.chunk", choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
        chunk({ role: "assistant", content: "" }, null);
        for (const word of text.split(" ")) chunk({ content: `${word} ` }, null);
        chunk({}, "stop");
        res.end("data: [DONE]\n\n");
        return;
      }
      res.writeHead(200, { "content-type": "application/json" }).end(
        JSON.stringify({
          ...base,
          object: "chat.completion",
          choices: [{ index: 0, message: { role: "assistant", content: text }, finish_reason: "stop" }],
          usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
        }),
      );
    });
  })
  .listen(port, "127.0.0.1");
