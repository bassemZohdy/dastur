"""Python client of Verdict, the decision runtime of Dastur.

    from dastur import Client, DasturError

    client = Client("http://127.0.0.1:8080", api_key=key)
    try:
        d = client.decide("refund-approval", {"amount": 40})
    except DasturError as e:
        ...  # no decision: never treat this as a yes
    if d.is_outcome("APPROVE"):
        ...

A call returns a Decision only when the runtime sent one. Everything else
raises DasturError: a refused request, a timeout, a connection that
failed, an answer that is not a decision.
"""

from .client import (
    BAD_RESPONSE,
    ESCALATE,
    FIRED,
    INDETERMINATE,
    NOT_APPLICABLE,
    TRANSPORT,
    Client,
    Decision,
    DasturError,
)

__all__ = [
    "Client",
    "Decision",
    "DasturError",
    "FIRED",
    "NOT_APPLICABLE",
    "INDETERMINATE",
    "ESCALATE",
    "TRANSPORT",
    "BAD_RESPONSE",
]
__version__ = "0.1.0"
