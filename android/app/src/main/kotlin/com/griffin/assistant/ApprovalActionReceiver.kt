package com.griffin.assistant

import android.app.NotificationManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import androidx.core.app.RemoteInput
import com.griffin.assistant.core.NotificationActions

/**
 * Handles one-tap notification actions (Approve, Decline, Reply RemoteInput, Roadblock options)
 * directly from the system notification shade without launching an Activity.
 */
class ApprovalActionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        val entityId = intent.getStringExtra(NotificationActions.EXTRA_ENTITY_ID)
        val kind = intent.getStringExtra(NotificationActions.EXTRA_KIND) ?: "approval"
        val notifId = intent.getIntExtra(NotificationActions.EXTRA_NOTIFICATION_ID, 0)
        val title = intent.getStringExtra(NotificationActions.EXTRA_TITLE) ?: "Griffin"
        val optionValue = intent.getStringExtra(NotificationActions.EXTRA_OPTION_VALUE)
        val replyText = RemoteInput.getResultsFromIntent(intent)
            ?.getCharSequence(NotificationActions.KEY_TEXT_REPLY)
            ?.toString()

        val app = context.applicationContext as GriffinApp
        val pendingResult = goAsync()

        app.net.execute {
            try {
                val backend = object : NotificationActions.Backend {
                    override fun decideApproval(id: String, approved: Boolean, editedText: String?) {
                        app.api.decideApproval(id, approved, editedText)
                    }

                    override fun respondRoadblock(id: String, answer: String, via: String) {
                        app.api.respondRoadblock(id, answer, via)
                    }

                    override fun refreshOutboxCursor() {
                        val prefs = context.getSharedPreferences("griffin_outbox", Context.MODE_PRIVATE)
                        val page = app.api.fetchOutbox("latest")
                        prefs.edit().putLong("cursor", page.cursor).apply()
                    }
                }

                val outcome = NotificationActions.execute(
                    action = action,
                    entityId = entityId,
                    kind = kind,
                    replyText = replyText,
                    optionValue = optionValue,
                    backend = backend,
                    statusOfError = { err -> (err as? ApiException)?.status ?: 0 },
                )

                if (notifId != 0) {
                    val updated = NotificationCompat.Builder(context, "griffin_task_updates")
                        .setSmallIcon(R.drawable.ic_stat_griffin)
                        .setContentTitle(title)
                        .setContentText(outcome.statusText)
                        .setAutoCancel(true)
                        .setOnlyAlertOnce(true)
                        .build()
                    val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
                    nm.notify(notifId, updated)
                }
            } finally {
                pendingResult.finish()
            }
        }
    }
}
