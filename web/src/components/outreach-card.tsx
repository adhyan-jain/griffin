"use client";

import * as React from "react";
import { Copy, Check, Download, ExternalLink, Send } from "lucide-react";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

export interface OutreachCardProps {
  name: string;
  title?: string;
  company?: string;
  profileUrl: string;
  message: string;
  channel?: "email" | "linkedin_dm" | "linkedin_note" | string;
  resumeUrl?: string;
  resumeName?: string;
  onSent?: () => void | Promise<void>;
  className?: string;
}

export function OutreachCard({
  name,
  title,
  company,
  profileUrl,
  message,
  channel = "linkedin_dm",
  resumeUrl = "/api/v1/storage/resumes/Adhyan_Jain_Resume_SDE.pdf",
  resumeName = "Adhyan_Jain_Resume_SDE.pdf",
  onSent,
  className,
}: OutreachCardProps) {
  const [copied, setCopied] = React.useState(false);
  const [sending, setSending] = React.useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(message);
      setCopied(true);
      toast.success("Message copied to clipboard");
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("Failed to copy message");
    }
  };

  const handleOpenProfile = () => {
    if (!profileUrl) return;
    const url = profileUrl.startsWith("http://") || profileUrl.startsWith("https://")
      ? profileUrl
      : `https://${profileUrl}`;
    window.open(url, "_blank", "noopener,noreferrer");
  };

  const handleDownloadResume = () => {
    if (!resumeUrl) return;
    const a = document.createElement("a");
    a.href = resumeUrl;
    a.download = resumeName;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    toast.success(`Downloading ${resumeName}`);
  };

  const handleMarkSent = async () => {
    if (!onSent) return;
    setSending(true);
    try {
      await onSent();
      toast.success(`Marked outreach to ${name} as sent`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to record sent outreach");
    } finally {
      setSending(false);
    }
  };

  return (
    <div
      data-testid="outreach-card"
      className={cn(
        "rounded-xl border bg-card p-5 text-card-foreground shadow-sm transition-all",
        className
      )}
    >
      <div className="flex flex-wrap items-start justify-between gap-3 mb-4">
        <div>
          <h3 className="font-semibold text-base leading-tight flex items-center gap-2">
            <span>{name}</span>
            {company && (
              <span className="text-xs font-normal text-muted-foreground px-2 py-0.5 rounded-md bg-muted">
                {company}
              </span>
            )}
          </h3>
          {title && <p className="text-xs text-muted-foreground mt-0.5">{title}</p>}
        </div>
        <div className="flex items-center gap-2">
          <span className="text-xs font-medium px-2 py-0.5 rounded-full bg-primary/10 text-primary uppercase tracking-wide">
            {channel === "linkedin_note" ? "Connection Note" : channel === "email" ? "Email" : "LinkedIn DM"}
          </span>
        </div>
      </div>

      <div className="relative mb-4 rounded-lg bg-muted/40 p-4 border border-border/50">
        <pre className="font-sans text-sm whitespace-pre-wrap leading-relaxed text-foreground/90 selection:bg-primary/20">
          {message}
        </pre>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 pt-2 border-t border-border/40">
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={handleCopy}
            className="gap-1.5"
            data-testid="copy-message-btn"
          >
            {copied ? <Check className="size-3.5 text-emerald-500" /> : <Copy className="size-3.5" />}
            {copied ? "Copied" : "Copy message"}
          </Button>

          <Button
            size="sm"
            variant="outline"
            onClick={handleDownloadResume}
            className="gap-1.5"
            data-testid="download-resume-btn"
          >
            <Download className="size-3.5" />
            Download resume
          </Button>

          {profileUrl && (
            <Button
              size="sm"
              variant="outline"
              onClick={handleOpenProfile}
              className="gap-1.5"
              data-testid="open-profile-btn"
            >
              <ExternalLink className="size-3.5" />
              Open profile
            </Button>
          )}
        </div>

        {onSent && (
          <Button
            size="sm"
            variant="default"
            disabled={sending}
            onClick={handleMarkSent}
            className="gap-1.5"
            data-testid="mark-sent-btn"
          >
            <Send className="size-3.5" />
            {sending ? "Marking..." : "I sent it"}
          </Button>
        )}
      </div>
    </div>
  );
}
