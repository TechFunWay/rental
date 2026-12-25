import request from './request'

export interface SecurityQAPair {
  question: string
  answer: string
}

export function getSecurityQuestions() {
  return request.get('/api/security/questions')
}

/** 保存自定义数量的安全问题（1-6 组）。 */
export function setSecurityQuestionsList(pairs: SecurityQAPair[]) {
  return request.post('/api/security/questions', { questions: pairs })
}

/** 兼容固定 3 组的旧签名。 */
export function setSecurityQuestions(q1: string, a1: string, q2: string, a2: string, q3: string, a3: string) {
  return setSecurityQuestionsList([
    { question: q1, answer: a1 },
    { question: q2, answer: a2 },
    { question: q3, answer: a3 },
  ])
}

export function getQuestionsByUsername(username: string) {
  return request.post('/api/security/forgot/username', { username })
}

export function verifyAnswersList(username: string, answers: string[]) {
  return request.post('/api/security/forgot/verify', { username, answers })
}

export function verifyAndResetList(username: string, answers: string[], newPassword: string) {
  return request.post('/api/security/forgot/reset', {
    username,
    answers,
    new_password: newPassword,
  })
}

/** 兼容固定 3 组的旧签名。 */
export function verifyAnswers(username: string, a1: string, a2: string, a3: string) {
  return verifyAnswersList(username, [a1, a2, a3])
}

export function verifyAndReset(username: string, a1: string, a2: string, a3: string, newPassword: string) {
  return verifyAndResetList(username, [a1, a2, a3], newPassword)
}
