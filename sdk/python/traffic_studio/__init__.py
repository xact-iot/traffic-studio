"""Traffic Studio scripting SDK (API-03) and Gymnasium environment (CTL-16).

``Studio`` calls the service's operations over REST through the XACT proxy.
Helpers queue comparison batches, wait for them and return results as pandas
data frames (lists of dicts when pandas is not installed). ``traffic_studio.gym``
has a Gymnasium environment that trains a controller through CAP.
"""

from .client import ApiError, Studio

__all__ = ["ApiError", "Studio"]
