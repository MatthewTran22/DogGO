import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  deleteAccount,
  getUserProfile,
  updateUserProfile,
} from '../endpoints'
import { queryKeys } from '../queryKeys'
import type { UserProfile } from '../../types'

export function useUserProfile() {
  return useQuery({
    queryKey: queryKeys.userProfile,
    queryFn: getUserProfile,
  })
}

export function useUpdateProfile() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: UserProfile) => updateUserProfile(body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.me })
      qc.invalidateQueries({ queryKey: queryKeys.userProfile })
    },
  })
}

export function useDeleteAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: deleteAccount,
    onSuccess: () => qc.clear(),
  })
}
