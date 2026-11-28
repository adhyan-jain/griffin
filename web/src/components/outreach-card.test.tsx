import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { OutreachCard, type OutreachCardProps } from "./outreach-card";

const render = (props: OutreachCardProps) =>
  renderToStaticMarkup(createElement(OutreachCard, props));

describe("OutreachCard", () => {
  const baseProps: OutreachCardProps = {
    name: "Riya Sharma",
    title: "Software Engineer II",
    company: "Razorpay",
    profileUrl: "https://www.linkedin.com/in/riya-sharma",
    message: "Hi Riya, hope you're doing well! I'm Adhyan, a CSE student at VIT. Would you consider referring me for SDE internship roles at Razorpay?",
    channel: "linkedin_dm",
    resumeName: "Adhyan_Jain_Resume_SDE.pdf",
    resumeUrl: "/api/v1/storage/resumes/Adhyan_Jain_Resume_SDE.pdf",
  };

  it("renders recipient details and message text", () => {
    const html = render(baseProps);
    expect(html).toContain("Riya Sharma");
    expect(html).toContain("Razorpay");
    expect(html).toContain("Software Engineer II");
    expect(html).toContain("Would you consider referring me");
    expect(html).toContain("LinkedIn DM");
  });

  it("renders send kit action buttons", () => {
    const html = render(baseProps);
    expect(html).toContain("Copy message");
    expect(html).toContain("Download resume");
    expect(html).toContain("Open profile");
  });

  it("renders connection note badge when channel is linkedin_note", () => {
    const html = render({
      ...baseProps,
      channel: "linkedin_note",
    });
    expect(html).toContain("Connection Note");
  });

  it("renders email badge when channel is email", () => {
    const html = render({
      ...baseProps,
      channel: "email",
    });
    expect(html).toContain("Email");
  });

  it("renders 'I sent it' button when onSent callback is passed", () => {
    const html = render({
      ...baseProps,
      onSent: () => {},
    });
    expect(html).toContain("I sent it");
  });
});
