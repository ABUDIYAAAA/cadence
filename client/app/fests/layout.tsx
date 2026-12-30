import React from "react";
import FestsLayoutClient from "./fests-layout-client";

export const instant = false;

export default function FestsLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return <FestsLayoutClient>{children}</FestsLayoutClient>;
}
