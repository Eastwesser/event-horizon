import api from './api';

export interface DayCount {
  day: string;
  count: number;
}

export interface RetentionPoint {
  day_n: number;
  rate: number;
}

/** Admin-only analytics endpoints (gateway RequireRole admin). */
export const analyticsApi = {
  dau: async (days = 30): Promise<{ days: DayCount[] }> => {
    const { data } = await api.get('/analytics/dau', { params: { days } });
    return data;
  },
  mau: async (days = 30): Promise<{ mau: number; window_days: number }> => {
    const { data } = await api.get('/analytics/mau', { params: { days } });
    return data;
  },
  commerce: async (mauDays = 30) => {
    const { data } = await api.get('/admin/metrics/commerce', { params: { mau_days: mauDays } });
    return data as {
      total_revenue_rub: number;
      paying_users: number;
      completed_payments: number;
      avg_revenue_per_payer_rub: number;
      ltv_proxy_per_payer_rub: number;
      arpu_per_mau_rub: number;
      mau_window_days: number;
    };
  },
  retention: async (cohortDaysAgo = 7, windowDays = 7) => {
    const { data } = await api.get('/analytics/retention', {
      params: { cohort_days_ago: cohortDaysAgo, window_days: windowDays },
    });
    return data as {
      cohort_day: string;
      cohort_size: number;
      points: RetentionPoint[];
    };
  },
};
