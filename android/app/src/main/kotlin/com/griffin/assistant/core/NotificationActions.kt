package com.griffin.assistant.core

/**
 * Pure intent-building, RemoteInput extraction, and receiver dispatch logic for approval & roadblock
 * notification actions. Kept free of Android runtime mocks so JUnit unit tests exercise every branch.
 */
object NotificationActions {
    const val ACTION_APPROVE = "com.griffin.assistant.ACTION_APPROVE"
    const val ACTION_DECLINE = "com.griffin.assistant.ACTION_DECLINE"
    const val ACTION_REPLY = "com.griffin.assistant.ACTION_REPLY"
    const val ACTION_OPTION = "com.griffin.assistant.ACTION_OPTION"
    const val ACTION_LISTEN = "com.griffin.assistant.ACTION_LISTEN_APPROVALS"
    const val ACTION_REFRESH_OUTBOX = "com.griffin.assistant.ACTION_REFRESH_OUTBOX"

    const val EXTRA_ENTITY_ID = "entity_id"
    const val EXTRA_KIND = "kind"
    const val EXTRA_NOTIFICATION_ID = "notification_id"
    const val EXTRA_OPTION_VALUE = "option_value"
    const val EXTRA_TITLE = "title"
    const val KEY_TEXT_REPLY = "key_text_reply"

    // Mirror Android PendingIntent flags so pure JUnit tests can verify FLAG_IMMUTABLE vs FLAG_MUTABLE.
    const val FLAG_UPDATE_CURRENT = 1 shl 27
    const val FLAG_IMMUTABLE = 1 shl 26
    const val FLAG_MUTABLE = 1 shl 25

    data class ActionSpec(
        val action: String,
        val label: String,
        val entityId: String,
        val kind: String,
        val notificationId: Int,
        val requestCode: Int,
        val pendingIntentFlags: Int,
        val usesRemoteInput: Boolean = false,
        val optionValue: String? = null,
    )

    /** Builds the notification actions for an outbox notice (`approval` or `roadblock`). */
    fun buildSpecs(notice: OutboxNotice, roadblockOptions: List<String> = emptyList()): List<ActionSpec> {
        val notifId = notificationIdFor(notice)
        val entityId = notice.entityId.ifEmpty { notice.id }
        val baseFlags = FLAG_UPDATE_CURRENT or FLAG_IMMUTABLE
        val mutableFlags = FLAG_UPDATE_CURRENT or FLAG_MUTABLE

        return when (notice.kind) {
            "approval" -> listOf(
                ActionSpec(
                    action = ACTION_APPROVE,
                    label = "Approve",
                    entityId = entityId,
                    kind = "approval",
                    notificationId = notifId,
                    requestCode = (entityId + ":approve").hashCode(),
                    pendingIntentFlags = baseFlags,
                ),
                ActionSpec(
                    action = ACTION_DECLINE,
                    label = "Decline",
                    entityId = entityId,
                    kind = "approval",
                    notificationId = notifId,
                    requestCode = (entityId + ":decline").hashCode(),
                    pendingIntentFlags = baseFlags,
                ),
                ActionSpec(
                    action = ACTION_REPLY,
                    label = "Reply",
                    entityId = entityId,
                    kind = "approval",
                    notificationId = notifId,
                    requestCode = (entityId + ":reply").hashCode(),
                    pendingIntentFlags = mutableFlags,
                    usesRemoteInput = true,
                ),
                ActionSpec(
                    action = ACTION_LISTEN,
                    label = "Listen",
                    entityId = entityId,
                    kind = "approval",
                    notificationId = notifId,
                    requestCode = (entityId + ":listen").hashCode(),
                    pendingIntentFlags = baseFlags,
                ),
            )
            "roadblock" -> buildList {
                roadblockOptions.take(3).forEachIndexed { idx, opt ->
                    add(
                        ActionSpec(
                            action = ACTION_OPTION,
                            label = opt.take(24),
                            entityId = entityId,
                            kind = "roadblock",
                            notificationId = notifId,
                            requestCode = (entityId + ":opt:" + idx).hashCode(),
                            pendingIntentFlags = baseFlags,
                            optionValue = opt,
                        )
                    )
                }
                add(
                    ActionSpec(
                        action = ACTION_REPLY,
                        label = "Reply",
                        entityId = entityId,
                        kind = "roadblock",
                        notificationId = notifId,
                        requestCode = (entityId + ":reply").hashCode(),
                        pendingIntentFlags = mutableFlags,
                        usesRemoteInput = true,
                    )
                )
            }
            else -> emptyList()
        }
    }

    /** Extracts and trims RemoteInput reply text, returning null if missing or blank. */
    fun parseRemoteInputText(raw: CharSequence?): String? =
        raw?.toString()?.trim()?.takeIf { it.isNotEmpty() }

    interface Backend {
        fun decideApproval(id: String, approved: Boolean, editedText: String? = null)
        fun respondRoadblock(id: String, answer: String, via: String = "android")
        fun refreshOutboxCursor()
    }

    data class Outcome(
        val success: Boolean,
        val statusText: String,
    )

    /**
     * Executes a notification action against [backend] and returns the updated notification status text.
     * Refreshes the outbox cursor after any completed or already-decided (409) action.
     */
    fun execute(
        action: String?,
        entityId: String?,
        kind: String?,
        replyText: String?,
        optionValue: String?,
        backend: Backend,
        statusOfError: (Throwable) -> Int,
    ): Outcome {
        val id = entityId?.trim().orEmpty()
        if (id.isEmpty()) {
            return Outcome(false, "Missing action ID")
        }
        return try {
            val statusText = when (action) {
                ACTION_APPROVE -> {
                    backend.decideApproval(id, approved = true, editedText = null)
                    "Approved ✓"
                }
                ACTION_DECLINE -> {
                    backend.decideApproval(id, approved = false, editedText = null)
                    "Declined"
                }
                ACTION_OPTION -> {
                    val answer = optionValue?.trim().orEmpty()
                    if (answer.isEmpty()) return Outcome(false, "Empty option")
                    backend.respondRoadblock(id, answer, "android")
                    "Answered: $answer ✓"
                }
                ACTION_REPLY -> {
                    val text = parseRemoteInputText(replyText)
                        ?: return Outcome(false, "Reply text was empty")
                    if (kind == "roadblock") {
                        backend.respondRoadblock(id, text, "android")
                        "Answered ✓"
                    } else {
                        backend.decideApproval(id, approved = true, editedText = text)
                        "Edited & Approved ✓"
                    }
                }
                else -> return Outcome(false, "Unknown action")
            }
            runCatching { backend.refreshOutboxCursor() }
            Outcome(true, statusText)
        } catch (t: Throwable) {
            val code = statusOfError(t)
            if (code == 409) {
                runCatching { backend.refreshOutboxCursor() }
                Outcome(false, "Already decided")
            } else {
                Outcome(false, t.message?.takeIf { it.isNotBlank() } ?: "Action failed (HTTP $code)")
            }
        }
    }
}
