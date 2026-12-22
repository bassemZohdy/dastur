package dev.dastur.opaclients;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import io.github.open_policy_agent.opa.OPAClient;
import io.github.open_policy_agent.opa.OPAResult;
import io.github.open_policy_agent.opa.openapi.OpaApiClient;
import io.github.open_policy_agent.opa.openapi.models.operations.ExecuteBatchPolicyWithInputRequest;
import io.github.open_policy_agent.opa.openapi.models.operations.ExecuteBatchPolicyWithInputRequestBody;
import io.github.open_policy_agent.opa.openapi.models.operations.ExecutePolicyRequest;
import io.github.open_policy_agent.opa.openapi.models.operations.ExecutePolicyWithInputRequest;
import io.github.open_policy_agent.opa.openapi.models.operations.ExecutePolicyWithInputRequestBody;
import io.github.open_policy_agent.opa.openapi.models.shared.Input;
import io.github.open_policy_agent.opa.openapi.models.shared.Security;
import io.github.open_policy_agent.opa.openapi.models.shared.SuccessfulPolicyResponse;
import java.io.PrintStream;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Optional;

/**
 * Driver of the Java client of OPA (io.github.open-policy-agent:opa, pinned in
 * pom.xml). It runs the cases that the Go test e2e/opa_clients_test.go sends
 * on stdin and writes one JSON line per case: the outcome the client gave. It
 * decides nothing.
 *
 * <p>The first argument picks the API. {@code opaclient} is the high-level
 * OPAClient, which is what most callers use. {@code openapi} is the low-level
 * OpaApiClient, which sends the same calls without the query parameters that
 * the high-level client adds (see docs/opa-compatibility.md).
 */
public final class Check {
    private static final ObjectMapper JSON = new ObjectMapper();

    private Check() {}

    public static void main(String[] args) throws Exception {
        boolean highLevel = args.length == 0 || !"openapi".equals(args[0]);
        // The results are the only thing on stdout; library output goes to stderr.
        PrintStream results = System.out;
        System.setOut(System.err);
        JsonNode in = JSON.readTree(System.in);
        String url = in.get("url").asText();
        String key = in.get("key").asText();
        String badKey = in.get("badKey").asText();
        Map<String, OPAClient> high = new LinkedHashMap<>();
        Map<String, OpaApiClient> low = new LinkedHashMap<>();
        high.put("good", new OPAClient(url, Map.of("Authorization", "Bearer " + key)));
        high.put("bad", new OPAClient(url, Map.of("Authorization", "Bearer " + badKey)));
        high.put("none", new OPAClient(url));
        low.put("good", lowClient(url, key));
        low.put("bad", lowClient(url, badKey));
        low.put("none", lowClient(url, null));
        for (JsonNode c : in.get("cases")) {
            ObjectNode line = JSON.createObjectNode();
            line.put("name", c.get("name").asText());
            try {
                String auth = c.get("auth").asText();
                String op = c.get("op").asText();
                String path = c.has("path") ? c.get("path").asText() : "";
                Object input = c.has("input") ? JSON.convertValue(c.get("input"), Object.class) : null;
                Object value = highLevel && !"get".equals(op)
                        ? runHigh(high.get(auth), op, path, input)
                        : runLow(low.get(auth), op, path, input);
                if (value == null) {
                    line.put("outcome", "undefined");
                } else {
                    line.put("outcome", "value");
                    line.set("value", JSON.valueToTree(value));
                }
            } catch (Exception e) {
                line.put("outcome", "error");
                line.put("error", describe(e));
            }
            results.println(JSON.writeValueAsString(line));
        }
    }

    /** runHigh makes one call with the high-level client. */
    private static Object runHigh(OPAClient client, String op, String path, Object input) throws Exception {
        switch (op) {
            case "check":
                return client.check(path, input);
            case "evaluate":
                return client.evaluate(path, input, Object.class);
            case "evaluateDefault":
                return client.evaluate(input, Object.class);
            case "evaluateBatch":
                return batchValues(client.evaluateBatch(path, castMap(input)));
            default:
                throw new IllegalArgumentException("unknown op " + op);
        }
    }

    /** runLow makes one call with the low-level client, as a caller that avoids the high-level one does. */
    private static Object runLow(OpaApiClient client, String op, String path, Object input) throws Exception {
        switch (op) {
            case "check":
            case "evaluate": {
                ExecutePolicyWithInputRequest req = ExecutePolicyWithInputRequest.builder()
                        .path(path)
                        .requestBody(ExecutePolicyWithInputRequestBody.builder().input(toInput(input)).build())
                        .build();
                var res = client.executePolicyWithInput().request(req).call();
                return policyValue(res.successfulPolicyResponse(), res.statusCode());
            }
            case "evaluateDefault": {
                var res = client.executeDefaultPolicyWithInput(toInput(input));
                return res.result().map(r -> r.value()).orElse(null);
            }
            case "evaluateBatch": {
                ExecuteBatchPolicyWithInputRequest req = ExecuteBatchPolicyWithInputRequest.builder()
                        .path(path)
                        .requestBody(ExecuteBatchPolicyWithInputRequestBody.builder()
                                .inputs(inputsOf(castMap(input)))
                                .build())
                        .build();
                var res = client.executeBatchPolicyWithInput().request(req).call();
                if (res.batchSuccessfulPolicyEvaluation().isEmpty()) {
                    throw new IllegalStateException("no batch answer, HTTP " + res.statusCode());
                }
                return res.batchSuccessfulPolicyEvaluation().get();
            }
            case "get": {
                var res = client.executePolicy().request(ExecutePolicyRequest.builder().path(path).build()).call();
                return policyValue(res.successfulPolicyResponse(), res.statusCode());
            }
            default:
                throw new IllegalArgumentException("unknown op " + op);
        }
    }

    /** lowClient is the low-level client with a bearer token, or with none. */
    private static OpaApiClient lowClient(String url, String token) {
        OpaApiClient.Builder b = OpaApiClient.builder().serverURL(url);
        if (token != null) {
            b.security(Security.builder().bearerAuth(token).build());
        }
        return b.build();
    }

    /** policyValue gives the result of a successful answer, null for no value, and fails when there is no answer. */
    private static Object policyValue(Optional<SuccessfulPolicyResponse> answer, int status) {
        if (answer.isEmpty()) {
            throw new IllegalStateException("no policy answer, HTTP " + status);
        }
        return answer.get().result().map(r -> r.value()).orElse(null);
    }

    /** batchValues fails when any entry failed, as the Go test expects of a failed case. */
    private static Object batchValues(Map<String, OPAResult> results) throws Exception {
        Map<String, Object> out = new LinkedHashMap<>();
        for (Map.Entry<String, OPAResult> e : results.entrySet()) {
            if (!e.getValue().success()) {
                throw e.getValue().getException();
            }
            out.put(e.getKey(), e.getValue().getValue());
        }
        return out;
    }

    private static Input toInput(Object input) {
        return Input.of(castMap(input));
    }

    private static Map<String, Input> inputsOf(Map<String, Object> inputs) {
        Map<String, Input> out = new LinkedHashMap<>();
        inputs.forEach((k, v) -> out.put(k, Input.of(castMap(v))));
        return out;
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> castMap(Object o) {
        return (Map<String, Object>) o;
    }

    /** describe names the exception and its cause. */
    private static String describe(Throwable e) {
        StringBuilder sb = new StringBuilder(e.getClass().getSimpleName());
        if (e.getMessage() != null) {
            sb.append(": ").append(e.getMessage());
        }
        if (e.getCause() != null) {
            sb.append(" (cause ").append(e.getCause().getClass().getSimpleName()).append(": ")
                    .append(e.getCause().getMessage()).append(")");
        }
        return sb.toString();
    }
}
