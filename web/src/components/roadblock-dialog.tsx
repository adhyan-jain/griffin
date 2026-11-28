"use client";

import { useState } from "react";
import { toast } from "sonner";
import { api, type Roadblock } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { Badge } from "@/components/ui/badge";

export interface RoadblockDialogProps {
  roadblock: Roadblock | null;
  open?: boolean;
  onClose: () => void;
  onAnswered?: (roadblock: Roadblock) => void;
}

export function RoadblockDialog({
  roadblock,
  open,
  onClose,
  onAnswered,
}: RoadblockDialogProps) {
  const [customAnswer, setCustomAnswer] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const isOpen = open !== undefined ? open : Boolean(roadblock);

  if (!roadblock) return null;

  async function handleAnswer(answer: string) {
    if (!roadblock) return;
    const trimmed = answer.trim();
    if (!trimmed) {
      toast.error("Please provide an answer.");
      return;
    }

    setSubmitting(true);
    try {
      const res = await api.respondRoadblock(roadblock.id, trimmed, "web");
      toast.success("Answer submitted; task resumed");
      setCustomAnswer("");
      if (onAnswered) {
        onAnswered(res.roadblock);
      }
      onClose();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to submit answer");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={isOpen} onOpenChange={(val) => { if (!val) onClose(); }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <div className="flex items-center gap-2">
            <Badge variant="outline" className="border-amber-500/50 text-amber-500 font-mono text-xs">
              ROADBLOCK
            </Badge>
            <DialogTitle className="text-base font-semibold">Clarification Needed</DialogTitle>
          </div>
          <DialogDescription className="text-sm pt-2 text-foreground font-medium whitespace-pre-wrap">
            {roadblock.question}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-3 py-2">
          {roadblock.options && roadblock.options.length > 0 && (
            <div className="flex flex-col gap-2">
              <span className="text-xs font-medium text-muted-foreground">Select an option:</span>
              <div className="grid grid-cols-1 gap-2">
                {roadblock.options.map((opt) => {
                  const isDefault = roadblock.default_option === opt;
                  return (
                    <Button
                      key={opt}
                      variant="outline"
                      className="justify-between h-auto py-2.5 px-3 text-left font-normal hover:border-primary"
                      disabled={submitting}
                      onClick={() => handleAnswer(opt)}
                    >
                      <span className="text-sm font-medium">{opt}</span>
                      {isDefault && (
                        <span className="text-[10px] uppercase tracking-wider font-mono text-muted-foreground bg-muted px-1.5 py-0.5 rounded">
                          Default
                        </span>
                      )}
                    </Button>
                  );
                })}
              </div>
            </div>
          )}

          {roadblock.allows_custom_input && (
            <div className="flex flex-col gap-2 pt-2 border-t border-border/50">
              <span className="text-xs font-medium text-muted-foreground">Or provide custom answer:</span>
              <Textarea
                placeholder="Type your response here..."
                value={customAnswer}
                onChange={(e) => setCustomAnswer(e.target.value)}
                disabled={submitting}
                className="resize-none h-20 text-sm"
              />
              <Button
                variant="default"
                size="sm"
                className="self-end"
                disabled={submitting || !customAnswer.trim()}
                onClick={() => handleAnswer(customAnswer)}
              >
                {submitting ? "Submitting..." : "Submit Answer"}
              </Button>
            </div>
          )}
        </div>

        <DialogFooter className="sm:justify-start">
          <p className="text-[11px] text-muted-foreground">
            Task execution is paused until answered or expires.
          </p>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
