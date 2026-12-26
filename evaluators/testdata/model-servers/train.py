# Trains the text classifier that deploy/ci/model-servers.sh serves with
# Seldon MLServer (FEAT-043). It runs inside the MLServer image, so the
# scikit-learn and joblib versions match the server's. Usage:
#   python - OUTPUT_PATH < train.py
# The labels are sorted as scikit-learn sorts the classes: billing, technical.
import sys

import joblib
from sklearn.feature_extraction.text import TfidfVectorizer
from sklearn.linear_model import LogisticRegression
from sklearn.pipeline import make_pipeline

BILLING = [
    "I was charged twice for my subscription this month",
    "Please refund the invoice amount on my card",
    "My bill is higher than the price on the plan",
    "Why was my payment declined when I paid the invoice",
    "I want a refund for the duplicate charge",
]
TECHNICAL = [
    "The API returns a 500 error on every request",
    "The app crashes when I open the settings page",
    "Login fails with a timeout after the update",
    "The server stopped responding and the database is down",
    "Uploads never finish and the page shows an error",
]

texts = BILLING + TECHNICAL
labels = ["billing"] * len(BILLING) + ["technical"] * len(TECHNICAL)
model = make_pipeline(TfidfVectorizer(), LogisticRegression(max_iter=1000))
model.fit(texts, labels)
joblib.dump(model, sys.argv[1])
print("classes", list(model.classes_))
