package com.griffin.assistant

import android.content.Context
import android.content.Intent
import android.net.Uri

data class ShareIntentSpec(
    val action: String,
    val type: String,
    val text: String,
    val streamUri: Uri?,
    val targetPackage: String?,
    val grantReadUriPermission: Boolean
)

object ShareToLinkedIn {
    const val LINKEDIN_PACKAGE = "com.linkedin.android"

    /**
     * Builds a specification for the share intent for testing and introspection.
     */
    fun buildSpec(text: String, resumeUri: Uri? = null, hasLinkedIn: Boolean = true): ShareIntentSpec {
        return ShareIntentSpec(
            action = Intent.ACTION_SEND,
            type = if (resumeUri != null) "application/pdf" else "text/plain",
            text = text,
            streamUri = resumeUri,
            targetPackage = if (hasLinkedIn) LINKEDIN_PACKAGE else null,
            grantReadUriPermission = resumeUri != null
        )
    }

    /**
     * Builds the Intent.ACTION_SEND with EXTRA_TEXT and optional EXTRA_STREAM.
     */
    fun buildSendIntent(text: String, resumeUri: Uri? = null): Intent {
        val intent = Intent(Intent.ACTION_SEND)
        intent.putExtra(Intent.EXTRA_TEXT, text)
        if (resumeUri != null) {
            intent.type = "application/pdf"
            intent.putExtra(Intent.EXTRA_STREAM, resumeUri)
            intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        } else {
            intent.type = "text/plain"
        }
        intent.setPackage(LINKEDIN_PACKAGE)
        return intent
    }

    /**
     * Creates an Intent to send the message (and optional resume) targeting LinkedIn if installed,
     * or wrapping in a system share chooser if LinkedIn is not installed.
     */
    fun createSendIntent(context: Context, text: String, resumeUri: Uri? = null): Intent {
        val hasLinkedIn = try {
            context.packageManager.getPackageInfo(LINKEDIN_PACKAGE, 0) != null
        } catch (_: Exception) {
            false
        }

        val intent = buildSendIntent(text, resumeUri)
        return if (hasLinkedIn) {
            intent
        } else {
            intent.setPackage(null)
            Intent.createChooser(intent, "Share via")
        }
    }
}
