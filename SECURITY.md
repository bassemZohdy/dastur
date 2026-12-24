# Security policy

## Report a vulnerability

Please do not open a public issue or pull request for a security problem. Report it privately on GitHub, with your GitHub account:

1. Open the [private report form](https://github.com/bassemZohdy/dastur/security/advisories/new). From the repository page it is under **Security and quality**, then **Report a vulnerability**.
2. Describe the problem and submit the report.

Only you and the maintainers can see the report. You get the answer there, and a fix can be prepared there before anything is public.

This helps to reproduce the problem:

- the version or commit, and the part it is in (Studio, Verdict, the operator, the mirror, an SDK, the command line);
- the settings that matter, and the policy and input if there are any;
- the steps, what an attacker needs for them, and what they gain.

Use made-up values. Leave out real tokens, keys, passwords and personal data.

## What to expect

There is no guaranteed response time and no bug bounty. Please keep the problem private until a fix is public. The fix is then described in a security advisory on GitHub, which names you if you want that.

## Supported versions

There is no release yet. Fixes go to `main`, so check that the problem is still there before you report it.

## Known findings

The [security review](docs/security-review.md) lists what was found so far, what was fixed, and what is left as it is with the reason. A new way to exploit something on that list is worth a report.

For a bug that is not a security problem, open an [issue](https://github.com/bassemZohdy/dastur/issues).
