"""
Firebase Cloud Messaging (web push) notifications for ListSync.

The Firebase Admin SDK is initialized lazily from a mounted service-account
file, so installs that do not use push notifications never touch credentials.
Tokens are stored in the local SQLite database by the web API and are addressed
by the signed-in user's email.
"""

import logging
import os
import threading
from pathlib import Path

from list_sync import database

logger = logging.getLogger(__name__)

# FCM's multicast endpoint accepts at most 500 registration tokens per call.
_MAX_TOKENS_PER_BATCH = 500


class _FirebaseState:
    """Lazy initialization state for the Firebase app."""

    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.initialized = False
        self.error: str | None = None


_state = _FirebaseState()


def _truthy(value: str | None) -> bool:
    return str(value or "").strip().lower() in ("1", "true", "yes", "on")


def _project_id() -> str:
    return (os.getenv("FCM_PROJECT_ID") or "apps-c1341").strip()


def _service_account_file() -> str:
    return (os.getenv("FCM_SERVICE_ACCOUNT_FILE") or os.getenv("GOOGLE_APPLICATION_CREDENTIALS") or "").strip()


def is_enabled() -> bool:
    """Return whether push sending is switched on for this deployment."""
    return _truthy(os.getenv("FCM_ENABLED"))


def is_configured() -> bool:
    """Return whether push is enabled and the service account is present."""
    return is_enabled() and bool(_service_account_file()) and Path(_service_account_file()).is_file()


def configuration_error() -> str | None:
    """Explain why push is unavailable, or return None when it is ready."""
    if not is_enabled():
        return "Push notifications are disabled (set FCM_ENABLED=true)."
    if not _service_account_file():
        return "FCM_SERVICE_ACCOUNT_FILE is not set."
    if not Path(_service_account_file()).is_file():
        return "The configured service-account file does not exist."
    return _state.error


def _get_app():
    """Initialize and return the Firebase app, or None when unavailable."""
    if not is_configured():
        return None

    with _state.lock:
        if _state.initialized:
            import firebase_admin

            try:
                return firebase_admin.get_app()
            except ValueError:
                return None

        try:
            import firebase_admin
            from firebase_admin import credentials

            try:
                app = firebase_admin.get_app()
            except ValueError:
                cred = credentials.Certificate(_service_account_file())
                app = firebase_admin.initialize_app(cred, {"projectId": _project_id()})
        except Exception as exc:  # pragma: no cover - depends on deployment credentials
            _state.error = f"Firebase initialization failed: {exc}"
            logger.exception("Failed to initialize Firebase Cloud Messaging")
            return None
        else:
            _state.initialized = True
            _state.error = None
            logger.info("Firebase Cloud Messaging initialized for project %s", _project_id())
            return app


def send_push(
    title: str,
    body: str,
    tokens: list[str] | None = None,
    data: dict[str, str] | None = None,
) -> dict:
    """Send one notification to the given tokens (or every registered token).

    Delivery is best-effort: a missing SDK, missing credentials or an FCM
    outage must never fail the caller that triggered the notification.
    """
    if not is_configured():
        return {"sent": 0, "failed": 0, "skipped": True}

    app = _get_app()
    if app is None:
        return {"sent": 0, "failed": 0, "skipped": True}

    tokens = tokens if tokens is not None else [row["token"] for row in database.list_fcm_tokens()]
    if not tokens:
        return {"sent": 0, "failed": 0, "skipped": True}

    body = body.strip()
    if len(body) > 240:
        body = f"{body[:237]}..."
    data = data or {}

    sent = 0
    failed = 0
    invalid_tokens: list[str] = []

    try:
        from firebase_admin import exceptions, messaging
    except Exception:  # pragma: no cover - dependency should be installed
        logger.exception("firebase-admin is not importable; skipping push notification")
        return {"sent": 0, "failed": 0, "skipped": True}

    webpush = messaging.WebpushConfig(
        notification=messaging.WebpushNotification(
            title=title,
            body=body,
            icon="/list-sync-logo.webp",
        ),
    )
    link = (os.getenv("FCM_WEB_LINK") or "").strip()
    if link.startswith("https://"):
        webpush.fcm_options = messaging.WebpushFCMOptions(link=link)

    for start in range(0, len(tokens), _MAX_TOKENS_PER_BATCH):
        batch = tokens[start : start + _MAX_TOKENS_PER_BATCH]
        message = messaging.MulticastMessage(
            tokens=batch,
            notification=messaging.Notification(title=title, body=body),
            data=data,
            webpush=webpush,
        )
        try:
            response = messaging.send_each_for_multicast(message, app=app)
        except Exception:
            logger.exception("Failed to send FCM multicast notification")
            failed += len(batch)
            continue

        sent += response.success_count
        failed += response.failure_count
        for token, result in zip(batch, response.responses, strict=True):
            if result.success:
                continue
            error = result.exception
            if isinstance(error, messaging.UnregisteredError | exceptions.InvalidArgumentError):
                invalid_tokens.append(token)
            logger.debug("FCM delivery failed for one token: %s", error)

    if invalid_tokens:
        try:
            removed = database.delete_fcm_tokens(invalid_tokens)
            logger.info("Removed %s stale FCM token(s)", removed)
        except Exception:
            logger.exception("Failed to remove stale FCM tokens")

    logger.info("FCM notification sent: %s delivered, %s failed", sent, failed)
    return {"sent": sent, "failed": failed, "skipped": False}


def send_to_fcm(
    summary_text: str,
    automated: bool = False,
    is_single_list: bool = False,
) -> dict:
    """Send a sync summary to every registered browser token."""
    if is_single_list:
        title = "📋 ListSync Single List Complete"
    else:
        title = "🎬 ListSync Sync Complete"
    return send_push(
        title,
        summary_text,
        data={
            "type": "sync_complete",
            "automated": "true" if automated else "false",
            "single_list": "true" if is_single_list else "false",
        },
    )
