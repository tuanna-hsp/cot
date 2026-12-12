import { useQuery } from "@tanstack/react-query";
import { ApiError, get, type User } from "./api";

export function useMe() {
  return useQuery<User, ApiError>({ queryKey: ["whoami"], queryFn: () => get<User>("/whoami"), retry: false, staleTime: 30000 });
}

export function useUIConfig() {
  return useQuery<{ dev: boolean }>({
    queryKey: ["ui-config"],
    queryFn: async () => (await fetch("/ui-config.json")).json(),
    staleTime: Infinity,
  });
}
