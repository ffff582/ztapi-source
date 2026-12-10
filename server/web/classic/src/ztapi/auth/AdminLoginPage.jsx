import React, { useEffect, useState } from 'react';
import { ArrowRight, LockKeyhole } from 'lucide-react';
import { adminTitle } from '../applicationSelection.js';
import { useAdminAuth } from './AdminAuthProvider';
import { AdminBrand, Aurora, ThemeToggle, trackLight } from '../layout/AdminV3Chrome.jsx';

export default function AdminLoginPage(props) {
  const auth = useAdminAuth();
  const [credentials, setCredentials] = useState({
    username: '',
    password: '',
  });
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    document.title = `登录 · ${adminTitle}`;
    return () => { document.title = adminTitle; };
  }, []);

  const updateField = (field) => (event) => {
    setCredentials((current) => ({ ...current, [field]: event.target.value }));
  };

  const submit = async (event) => {
    event.preventDefault();
    setPending(true);
    setError('');
    try {
      const session = await auth.login(credentials);
      props.onSuccess?.(session);
    } catch {
      setError('管理员登录失败。');
    } finally {
      setPending(false);
    }
  };

  return (
    <main className='ztapi-admin-login v3-login'>
      <Aurora />
      <div className='v3-login-actions'><ThemeToggle /></div>
      <section className='v3-glass v3-login-card' onPointerMove={trackLight}>
      <AdminBrand><h1 aria-label='管理员登录'>ZTAPI 指挥中心</h1><p>管理员登录</p></AdminBrand>
      <form onSubmit={submit}>
        <label htmlFor='admin-username'>用户名</label>
        <input
          id='admin-username'
          name='username'
          autoComplete='username'
          value={credentials.username}
          onChange={updateField('username')}
          required
        />
        <label htmlFor='admin-password'>密码</label>
        <input
          id='admin-password'
          name='password'
          type='password'
          autoComplete='current-password'
          value={credentials.password}
          onChange={updateField('password')}
          required
        />
        <button type='submit' className='v3-btn v3-primary' aria-label={pending ? undefined : '登录'} disabled={pending}>
          {pending ? '登录中...' : '登录指挥中心'}<ArrowRight aria-hidden='true' size={16} />
        </button>
        {error ? <p role='alert'>{error}</p> : null}
      </form>
      <div className='v3-login-foot'><span><LockKeyhole aria-hidden='true' size={13} /> 管理员访问</span><span>{window.location.hostname}</span></div>
      </section>
    </main>
  );
}
