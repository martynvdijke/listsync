"""Browser push (Firebase Cloud Messaging) registration API."""

import logging
import os

from fastapi import APIRouter, HTTPException, Request

from list_sync import database
from list_sync.notifications import fcm

logger = logging.getLogger(__name__)

router = APIRouter()

_MAX_TOKEN_LENGTH = 4096


def _identity(request: Request) -> tuple[str, str]:
    """Read the signed-in identity injected by the Nuxt server proxy.

    The browser never supplies this header directly: Nuxt resolves the OIDC
    session (or Authelia forward-auth headers) and adds it when proxying.
    """
    email = (request.headers.get("x-listsync-user") or "").strip().lower()
    name = (request.headers.get("x-listsync-user-name") or "").strip()
    return email, name


def _validated_token(payload: dict) -> str:
    token = str(payload.get("token") or "").strip()
    if not token:
        raise HTTPException(status_code=400, detail="A push registration token is required")
    if len(token) > _MAX_TOKEN_LENGTH:
        raise HTTPException(status_code=400, detail="Push registration token is too long")
    return token


@router.get("/api/notifications/push/status")
async def push_status(request: Request):
    """Report whether web push is available and how many devices are registered."""
    email, _ = _identity(request)
    return {
        "enabled": fcm.is_enabled(),
        "configured": fcm.is_configured(),
        "project_id": (os.getenv("FCM_PROJECT_ID") or "apps-c1341").strip(),
        "vapid_public_key": (os.getenv("FCM_VAPID_PUBLIC_KEY") or "").strip(),
        "error": fcm.configuration_error(),
        "token_count": database.count_fcm_tokens(),
        "user_token_count": database.count_fcm_tokens(email) if email else 0,
    }


@router.post("/api/notifications/push/register")
async def register_push_token(request: Request):
    """Store the browser's FCM token against the signed-in user."""
    try:
        payload = await request.json()
    except Exception:
        payload = {}
    if not isinstance(payload, dict):
        raise HTTPException(status_code=400, detail="Invalid request body")

    token = _validated_token(payload)
    email, name = _identity(request)
    user_agent = (request.headers.get("x-listsync-user-agent") or payload.get("user_agent") or "")[:400]

    try:
        database.register_fcm_token(token, user_email=email, user_name=name, user_agent=str(user_agent))
    except Exception as exc:
        logger.exception("Failed to store FCM token")
        raise HTTPException(status_code=500, detail="Could not store the push registration") from exc

    logger.info("Registered FCM token for %s", email or "anonymous user")
    return {
        "success": True,
        "token_count": database.count_fcm_tokens(email) if email else database.count_fcm_tokens(),
    }


@router.post("/api/notifications/push/unregister")
async def unregister_push_token(request: Request):
    """Remove one browser token (called when the user disables notifications)."""
    try:
        payload = await request.json()
    except Exception:
        payload = {}
    if not isinstance(payload, dict):
        raise HTTPException(status_code=400, detail="Invalid request body")

    token = _validated_token(payload)
    email, _ = _identity(request)
    removed = database.unregister_fcm_token(token, user_email=email or None)
    return {"success": True, "removed": removed}


@router.post("/api/notifications/push/test")
async def test_push_notification(request: Request):
    """Send a test notification to the calling user's registered devices."""
    if not fcm.is_configured():
        raise HTTPException(
            status_code=400, detail=fcm.configuration_error() or "Push notifications are not configured"
        )

    email, _ = _identity(request)
    tokens = [row["token"] for row in database.list_fcm_tokens(email or None)]
    if not tokens:
        raise HTTPException(status_code=400, detail="No browser is registered for push notifications yet")

    result = fcm.send_push(
        "🧪 ListSync Push Test",
        "If you can see this, browser push notifications are working.",
        tokens=tokens,
        data={"type": "test"},
    )
    if result.get("failed") and not result.get("sent"):
        raise HTTPException(status_code=502, detail="Firebase rejected the test notification")
    return {"success": True, **result}
