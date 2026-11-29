package com.griffin.assistant

import android.os.Handler
import android.os.Looper
import java.util.Locale

/** Pure voice-approval command parser and prompt builder (tested in JUnit without Android runtime). */
object VoiceApprovalParser {
    const val TIMEOUT_MS = 8_000L

    sealed class Command {
        data object Approve : Command()
        data object Decline : Command()
        data object Skip : Command()
        data object Repeat : Command()
        data class EditTo(val text: String) : Command()
        data object Unknown : Command()
    }

    /** Returns true when a wake-word utterance asks Griffin to read pending approvals. */
    fun isReadApprovalsTrigger(utterance: String): Boolean {
        val norm = utterance.trim().lowercase(Locale.ROOT)
        return norm == "read my approvals" ||
            norm == "read approvals" ||
            norm == "check my approvals" ||
            norm == "pending approvals" ||
            norm.startsWith("read my approval")
    }

    /** Parses a spoken response during a voice-approval session. */
    fun parseCommand(utterance: String): Command {
        val trimmed = utterance.trim()
        if (trimmed.isEmpty()) return Command.Unknown
        val lower = trimmed.lowercase(Locale.ROOT)

        // "edit to <the rest>" preserves original casing/punctuation of the edited text.
        val editPrefix = Regex("""^(?:edit\s+to|change\s+to|edit\s+it\s+to)\s+(.+)$""", RegexOption.IGNORE_CASE)
        editPrefix.find(trimmed)?.let { m ->
            val rest = m.groupValues[1].trim()
            if (rest.isNotEmpty()) return Command.EditTo(rest)
        }

        return when {
            lower == "approve" || lower == "approved" || lower == "yes" || lower == "send" || lower == "send it" ->
                Command.Approve
            lower == "decline" || lower == "reject" || lower == "no" || lower == "cancel" ->
                Command.Decline
            lower == "skip" || lower == "next" ->
                Command.Skip
            lower == "repeat" || lower == "say again" || lower == "again" ->
                Command.Repeat
            else -> Command.Unknown
        }
    }

    /** Formats the spoken prompt for one pending approval item. */
    fun formatPrompt(item: ApprovalItem): String {
        val actionLabel = item.actionType.replace('_', ' ').lowercase(Locale.ROOT).ifBlank { "action" }
        val toPart = if (item.recipient.isNotBlank()) " to ${item.recipient}" else ""
        val summaryPart = item.summary.trim().ifBlank { "No summary provided" }
        return "Pending $actionLabel$toPart: $summaryPart. Say approve, decline, skip, repeat, or edit to followed by your text."
    }

    /** Formats confirmation speech after an approval decision. */
    fun formatConfirmation(verb: String, item: ApprovalItem): String {
        val actionLabel = item.actionType.replace('_', ' ').lowercase(Locale.ROOT).ifBlank { "action" }
        val toPart = if (item.recipient.isNotBlank()) " to ${item.recipient}" else ""
        return "$verb: $actionLabel$toPart."
    }
}

/**
 * Guides the owner through pending approvals over earbuds/speaker using [Speaker] and [Listener],
 * with an 8-second silence timeout that exits cleanly without modifying anything.
 */
class VoiceApproval(
    private val app: GriffinApp,
    private val listener: Listener,
    private val refreshCursor: () -> Unit,
    private val onDone: () -> Unit,
) {
    private val main = Handler(Looper.getMainLooper())
    private var queue: List<ApprovalItem> = emptyList()
    private var index = 0
    @Volatile
    var active: Boolean = false
        private set

    private val timeoutRunnable = Runnable {
        if (active) {
            app.dlog("voice approval: 8s silence timeout")
            stop()
        }
    }

    /** Starts reading pending approvals (optionally prioritizing [focusEntityId]). */
    fun start(focusEntityId: String? = null) {
        if (!app.api.signedIn) {
            app.speaker.say("Please sign in in the Griffin app first.")
            onDone()
            return
        }
        active = true
        app.net.execute {
            val items = try {
                app.api.listPendingApprovals()
            } catch (e: Exception) {
                main.post {
                    active = false
                    app.speaker.say("Could not load pending approvals.")
                    onDone()
                }
                return@execute
            }

            main.post {
                if (!active) return@post
                if (items.isEmpty()) {
                    active = false
                    app.speaker.say("You have no pending approvals.")
                    onDone()
                    return@post
                }
                queue = if (!focusEntityId.isNullOrBlank()) {
                    val focused = items.filter { it.id == focusEntityId }
                    val rest = items.filter { it.id != focusEntityId }
                    focused + rest
                } else {
                    items
                }
                index = 0
                presentCurrent()
            }
        }
    }

    fun stop() {
        main.removeCallbacks(timeoutRunnable)
        active = false
        onDone()
    }

    /** Handles a spoken utterance while [active] is true. Returns true if consumed. */
    fun onUtterance(text: String): Boolean {
        if (!active) return false
        main.removeCallbacks(timeoutRunnable)

        val item = queue.getOrNull(index) ?: run {
            stop()
            return true
        }

        when (val cmd = VoiceApprovalParser.parseCommand(text)) {
            VoiceApprovalParser.Command.Approve -> decideAndAdvance(item, approved = true, editedText = null)
            VoiceApprovalParser.Command.Decline -> decideAndAdvance(item, approved = false, editedText = null)
            is VoiceApprovalParser.Command.EditTo -> decideAndAdvance(item, approved = true, editedText = cmd.text)
            VoiceApprovalParser.Command.Repeat -> presentCurrent()
            VoiceApprovalParser.Command.Skip -> {
                index++
                presentCurrent()
            }
            VoiceApprovalParser.Command.Unknown -> {
                // Re-arm the 8s silence timeout if unrecognized speech arrived.
                armListenWindow()
            }
        }
        return true
    }

    private fun presentCurrent() {
        val item = queue.getOrNull(index)
        if (item == null) {
            active = false
            app.speaker.say("Done with approvals.")
            onDone()
            return
        }
        app.speaker.say(VoiceApprovalParser.formatPrompt(item)) {
            main.post {
                if (active) armListenWindow()
            }
        }
    }

    private fun armListenWindow() {
        main.removeCallbacks(timeoutRunnable)
        main.postDelayed(timeoutRunnable, VoiceApprovalParser.TIMEOUT_MS)
        listener.listenOnce()
    }

    private fun decideAndAdvance(item: ApprovalItem, approved: Boolean, editedText: String?) {
        app.net.execute {
            val spoken = try {
                app.api.decideApproval(item.id, approved, editedText)
                runCatching { refreshCursor() }
                val verb = when {
                    !approved -> "Declined"
                    !editedText.isNullOrBlank() -> "Edited and approved"
                    else -> "Approved"
                }
                VoiceApprovalParser.formatConfirmation(verb, item)
            } catch (e: ApiException) {
                if (e.status == 409) {
                    runCatching { refreshCursor() }
                    "Already decided."
                } else {
                    "Could not decide approval: ${e.message}"
                }
            } catch (e: Exception) {
                "Could not reach Griffin."
            }

            main.post {
                if (!active) return@post
                index++
                if (index < queue.size) {
                    app.speaker.say(spoken) {
                        main.post {
                            if (active) presentCurrent()
                        }
                    }
                } else {
                    active = false
                    app.speaker.say(spoken)
                    onDone()
                }
            }
        }
    }
}
