export type ActionParam = {
  name: string;
  type: string;
  required: boolean;
  desc: string;
};

export type ActionDoc = {
  name: string;
  category: string;
  summary: string;
  aliases?: string[];
  type: "onebot" | "bf";
  params?: ActionParam[];
};
